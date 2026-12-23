package main

import (
	"compress/gzip"
	"embed"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"sort"
	"strings"
	"sync"

	"github.com/Code-Sphere-Development/HomeSphere/sdk/go/pluginsdk"
)

// The explanatory texts of HMS codes and print errors in German and English,
// taken from ha-bambulab (pybambu/hms_error_text, MIT, license text in
// hms_error_text/LICENSE; the files are the original ones, gzip-compressed
// JSON). Only the file of the system language is read, on first use.
//
//go:embed hms_error_text/hms_de.json.gz hms_error_text/hms_en.json.gz
var hmsFiles embed.FS

// hmsTable holds the texts of one language: device_hms is keyed by the
// 16 hex digits of an HMS code, device_error by the 8 hex digits of a print
// error. Every code maps texts to the models they are for; an empty list
// means all models.
type hmsTable struct {
	HMS   map[string]map[string][]string `json:"device_hms"`
	Error map[string]map[string][]string `json:"device_error"`
}

var hmsTables = map[string]func() *hmsTable{
	"de": sync.OnceValue(func() *hmsTable { return loadHMSTable("de") }),
	"en": sync.OnceValue(func() *hmsTable { return loadHMSTable("en") }),
}

func loadHMSTable(lang string) *hmsTable {
	t := &hmsTable{}
	f, err := hmsFiles.Open("hms_error_text/hms_" + lang + ".json.gz")
	if err != nil {
		return t
	}
	defer f.Close()
	zr, err := gzip.NewReader(f)
	if err != nil {
		return t
	}
	defer zr.Close()
	b, err := io.ReadAll(io.LimitReader(zr, 16<<20))
	if err != nil {
		return t
	}
	_ = json.Unmarshal(b, t)
	return t
}

// pick returns the text for the model; else the one for all models. Several
// candidates are tried in alphabetical order so the result is stable.
func pickText(entry map[string][]string, model string) string {
	texts := make([]string, 0, len(entry))
	for txt := range entry {
		texts = append(texts, txt)
	}
	sort.Strings(texts)
	for _, txt := range texts {
		for _, m := range entry[txt] {
			if model != "" && strings.EqualFold(m, model) {
				return txt
			}
		}
	}
	for _, txt := range texts {
		if len(entry[txt]) == 0 {
			return txt
		}
	}
	return ""
}

// hmsText explains an HMS code ("0300_0100_0001_0007"), "" if unknown.
func hmsText(locale, model, code string) string {
	return pickText(hmsTables[normalizeLocale(locale)]().HMS[strings.ReplaceAll(code, "_", "")], model)
}

// printErrorText explains a print error code ("0700_8006"), "" if unknown.
func printErrorText(locale, model, code string) string {
	return pickText(hmsTables[normalizeLocale(locale)]().Error[strings.ReplaceAll(code, "_", "")], model)
}

// hmsStatusCodes are HMS codes the printer uses for routine progress rather
// than a problem (ha-bambulab const.py HMS_STATUS_CODES).
var hmsStatusCodes = map[string]bool{
	"0C00_0300_0003_000B": true, // inspecting the first layer
}

// Severity scale and modules of an HMS entry (ha-bambulab const.py
// HMS_SEVERITY_LEVELS and HMS_MODULES). The severity is the upper half of
// "code", the module the top byte of "attr".
var hmsSeverities = map[uint32]string{1: "fatal", 2: "serious", 3: "common", 4: "info"}

var hmsModules = map[uint32]string{0x05: "mainboard", 0x0C: "xcam", 0x07: "ams", 0x08: "toolhead", 0x03: "mc"}

// hmsEntry is one active HMS message.
type hmsEntry struct {
	code     string // "0300_0100_0001_0007"
	severity string // fatal, serious, common, info or unknown
	module   string // mainboard, xcam, ams, toolhead, mc or unknown
}

// rank orders severities, most severe first; unknown comes last.
func (e hmsEntry) rank() int {
	switch e.severity {
	case "fatal":
		return 1
	case "serious":
		return 2
	case "common":
		return 3
	case "info":
		return 4
	}
	return 5
}

// problem says whether the entry needs attention (fatal or serious).
func (e hmsEntry) problem() bool { return e.severity == "fatal" || e.severity == "serious" }

// hmsPair reads attr and code of one print.hms entry as 32-bit numbers.
func hmsPair(e any) (attr, code uint32, ok bool) {
	m, isMap := e.(map[string]any)
	if !isMap {
		return 0, 0, false
	}
	a, ok1 := toFloat(m["attr"])
	c, ok2 := toFloat(m["code"])
	if !ok1 || !ok2 || a < 0 || c < 0 || a > math.MaxUint32 || c > math.MaxUint32 {
		return 0, 0, false
	}
	return uint32(a), uint32(c), true
}

func hmsCode(attr, code uint32) string {
	return fmt.Sprintf("%04X_%04X_%04X_%04X", attr>>16, attr&0xffff, code>>16, code&0xffff)
}

// hmsEntries lists the active HMS messages, most severe first, then by code,
// without repeats. Entries without a code and the routine status codes are
// left out.
func (s *printState) hmsEntries() []hmsEntry {
	list, _ := s.print["hms"].([]any)
	seen := map[string]bool{}
	var out []hmsEntry
	for _, e := range list {
		attr, code, ok := hmsPair(e)
		if !ok || attr == 0 || code == 0 {
			continue
		}
		c := hmsCode(attr, code)
		if seen[c] || hmsStatusCodes[c] {
			continue
		}
		seen[c] = true
		en := hmsEntry{code: c, severity: "unknown", module: "unknown"}
		if v, ok := hmsSeverities[code>>16]; ok {
			en.severity = v
		}
		if v, ok := hmsModules[attr>>24]; ok {
			en.module = v
		}
		out = append(out, en)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].rank() != out[j].rank() {
			return out[i].rank() < out[j].rank()
		}
		return out[i].code < out[j].code
	})
	return out
}

// printErrorCode returns the running print's error code ("0700_8006"), if
// the printer reports one.
func (s *printState) printErrorCode() (string, bool) {
	pe, ok := s.num("print_error")
	if !ok || pe <= 0 || pe > math.MaxUint32 {
		return "", false
	}
	e := uint32(pe)
	return fmt.Sprintf("%04X_%04X", e>>16, e&0xffff), true
}

// hmsDefs are the details of the active HMS messages and of the print error
// (the "error" capability keeps the plain list of codes): the number of
// messages, the most severe one with code, module and text in the system
// language, and the print error with its text.
func hmsDefs(sp spec, locale string, s *printState) []capDef {
	id := func(k string) string { return sp.Serial + "/" + k }
	t := func(k string) string { return text(locale, k) }
	var out []capDef
	add := func(c pluginsdk.Capability, f func(*printState) value) { out = append(out, capDef{c, f}) }
	labelled := func(c pluginsdk.Capability, prefix string) pluginsdk.Capability {
		l := map[string]string{}
		if prefix != "" {
			l = labels(locale, prefix)
		}
		l["none"] = t("none")
		c.Attributes = map[string]any{"value_labels": l}
		return c
	}
	_, hasHMS := s.print["hms"]
	if hasHMS {
		add(sensorCap(id("hms_count"), "hms_count", t("hms_count"), "", "", false), func(s *printState) value {
			if _, ok := s.print["hms"]; !ok {
				return unknownValue
			}
			return known("value", float64(len(s.hmsEntries())))
		})
		top := func(f func(hmsEntry) value, none value) func(*printState) value {
			return func(s *printState) value {
				if _, ok := s.print["hms"]; !ok {
					return unknownValue
				}
				e := s.hmsEntries()
				if len(e) == 0 {
					return none
				}
				return f(e[0])
			}
		}
		add(labelled(sensorCap(id("hms_severity"), "hms_severity", t("hms_severity"), "", "", false), "hms_sev_"),
			top(func(e hmsEntry) value {
				v := known("value", e.severity)
				if e.problem() {
					v.reported["problem"] = true
				}
				return v
			}, known("value", "none")))
		add(labelled(sensorCap(id("hms_code"), "hms_code", t("hms_code"), "", "", false), ""),
			top(func(e hmsEntry) value { return known("value", "HMS_"+e.code) }, known("value", "none")))
		add(sensorCap(id("hms_text"), "hms_text", t("hms_text"), "", "", false),
			top(func(e hmsEntry) value { return known("value", hmsText(locale, hmsModel(sp, s), e.code)) }, known("value", "")))
		add(labelled(sensorCap(id("hms_module"), "hms_module", t("hms_module"), "", "", true), "hms_mod_"),
			top(func(e hmsEntry) value { return known("value", e.module) }, known("value", "none")))
	}
	if _, ok := s.print["print_error"]; ok {
		add(labelled(sensorCap(id("print_error_code"), "print_error_code", t("print_error_code"), "", "", false), ""),
			func(s *printState) value {
				if _, ok := s.print["print_error"]; !ok {
					return unknownValue
				}
				if c, ok := s.printErrorCode(); ok {
					return known("value", c)
				}
				return known("value", "none")
			})
		add(sensorCap(id("print_error_text"), "print_error_text", t("print_error_text"), "", "", false), func(s *printState) value {
			if _, ok := s.print["print_error"]; !ok {
				return unknownValue
			}
			c, ok := s.printErrorCode()
			if !ok {
				return known("value", "")
			}
			return known("value", printErrorText(locale, hmsModel(sp, s), c))
		})
	}
	return out
}

// hmsModel is the model code the texts are looked up for ("P3C", "A1MINI"),
// "" if the printer's model is not known by its code.
func hmsModel(sp spec, s *printState) string {
	code := strings.ToUpper(strings.TrimSpace(sp.Model))
	for _, c := range productCodes {
		if c == code {
			return code
		}
	}
	return modelFromProduct(s.product)
}
