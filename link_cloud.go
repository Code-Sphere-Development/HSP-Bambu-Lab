package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"

	"github.com/eclipse/paho.mqtt.golang/packets"
)

// cloudLinker connects to the Bambu cloud broker of the account's region
// (pybambu bambu_client.py: client.tls_set() with the system CAs, user name
// "u_<uid>", the access token as password, topics device/<serial>/report and
// /request). The certificate is verified normally against the system CAs;
// there is no pinning and no skipped verification.
type cloudLinker struct {
	h *handler

	// Only tests set these: the broker address (the broker's region
	// address is fixed in cloudRegions) and the trusted roots.
	broker string
	roots  *x509.CertPool
}

type cloudCred struct {
	region, userID, token string
}

func (l *cloudLinker) dial(ctx context.Context, s spec, cb callbacks) (conn, string, error) {
	cred, err := l.h.cloudCreds()
	if err != nil {
		return nil, "", err
	}
	broker := l.broker
	if broker == "" {
		broker = cloudRegions[cred.region].mqtt
	}
	host, _, err := net.SplitHostPort(broker)
	if err != nil {
		return nil, "", err
	}
	tlsCfg := &tls.Config{MinVersion: tls.VersionTLS12, ServerName: host, RootCAs: l.roots}
	mapErr := func(err error) error {
		if errors.Is(err, packets.ErrorRefusedBadUsernameOrPassword) || errors.Is(err, packets.ErrorRefusedNotAuthorised) {
			// The cloud does not take the token (expired, revoked or the
			// password was changed): no new attempt until a new login.
			l.h.cloudExpired()
			return errCloudAuth
		}
		return err
	}
	c, err := connectMQTT(ctx, mqttOptions("ssl://"+broker, cred.userID, cred.token, tlsCfg, cb), s.Serial, cb, mapErr)
	return c, "", err
}
