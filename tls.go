package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"net"
	"time"
)

func serverCertificate(certPath, keyPath string, development bool) (tls.Certificate, error) {
	if !development {
		if certPath == "" || keyPath == "" {
			return tls.Certificate{}, errors.New("请同时指定 -tls-cert 和 -tls-key，本地预览可使用 -dev-tls")
		}
		return tls.LoadX509KeyPair(certPath, keyPath)
	}
	if certPath != "" || keyPath != "" {
		return tls.Certificate{}, errors.New("开发证书和指定的 TLS 证书只能使用一种")
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, err
	}
	now := time.Now()
	template := &x509.Certificate{
		Subject:     pkix.Name{CommonName: "KubeAtlas localhost"},
		NotBefore:   now.Add(-time.Minute),
		NotAfter:    now.Add(24 * time.Hour),
		DNSNames:    []string{"localhost"},
		IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1), net.IPv6loopback},
		KeyUsage:    x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		return tls.Certificate{}, err
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, nil
}
