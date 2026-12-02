package main

import "strings"

// models maps the model code of the network announcement (header
// DevModel.bambu.com) to the product name. Taken from public descriptions of
// the announcement; not verified against every printer.
var models = map[string]string{
	"BL-P001": "X1 Carbon",
	"BL-P002": "X1",
	"C13":     "X1E",
	"C11":     "P1P",
	"C12":     "P1S",
	"N1":      "A1 mini",
	"N2S":     "A1",
	"O1D":     "H2D",
	"O1S":     "H2S",
	"O1C":     "H2C",
	"N7":      "P2S",
}

// serialModels maps the first three characters of the serial number to the
// product name; used only if the announcement did not name the model.
var serialModels = map[string]string{
	"00M": "X1 Carbon",
	"00W": "X1",
	"03W": "X1E",
	"01S": "P1P",
	"01P": "P1S",
	"030": "A1 mini",
	"039": "A1",
	"094": "H2D",
}

// enclosedModels have a heated, measured chamber (chamber_temper is real).
var enclosedModels = map[string]bool{"X1 Carbon": true, "X1": true, "X1E": true, "H2D": true, "H2S": true, "H2C": true, "P2S": true}

// modelName returns the product name for a model code, else by serial prefix, else "".
func modelName(code, serial string) string {
	if n, ok := models[strings.ToUpper(strings.TrimSpace(code))]; ok {
		return n
	}
	if len(serial) >= 3 {
		return serialModels[strings.ToUpper(serial[:3])]
	}
	return ""
}
