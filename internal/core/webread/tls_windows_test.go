//go:build windows

package webread

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"errors"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
)

func TestReadCertificateFetchesNothing(t *testing.T) {
	t.Parallel()
	for _, row := range []string{"missing issuer", "cross-certificate points"} {
		t.Run(row, func(t *testing.T) {
			t.Parallel()
			var connections, requests atomic.Int32
			listener := httptest.NewUnstartedServer(http.NotFoundHandler())
			listener.Config.ConnState = func(_ net.Conn, state http.ConnState) {
				if state == http.StateNew {
					connections.Add(1)
				}
			}
			listener.Start()
			t.Cleanup(func() {
				listener.Close()
				if n := connections.Load(); n != 0 {
					t.Errorf("certificate addresses received %d connections", n)
				}
			})
			// Windows caches retrievals by URL. No issuer or trust anchor is
			// installed on the machine or supplied in the TLS handshake.
			base := listener.URL + "/" + rand.Text()
			cross := row == "cross-certificate points"
			cert := missingIssuerCertificate(t, base, cross)
			server := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
				requests.Add(1)
			}))
			server.Config.ErrorLog = log.New(io.Discard, "", 0)
			server.TLS = &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}
			server.StartTLS()
			t.Cleanup(func() {
				server.Close()
				if n := requests.Load(); n != 0 {
					t.Errorf("untrusted site received %d requests", n)
				}
			})
			asked := pageAddress(t, server.URL+"/")
			checks := 0
			_, failure := Read(t.Context(), asked, func(ledger.WebSite, bool) Decision {
				checks++
				return Allowed
			})
			if failure == nil || *failure != (Failure{Cause: TLSFailed, Site: asked.Site()}) || checks != 1 {
				t.Fatalf("TLS refusal: %#v, authorization checks %d", failure, checks)
			}
			// The engine can ignore this extension on an untrusted leaf. A
			// generic trust failure alone would not prove we screened it.
			if cross {
				err := verifyServer(asked.Site().Host, []*x509.Certificate{server.Certificate()})
				if !errors.Is(err, errCrossCertificate) {
					t.Fatalf("cross-certificate point not screened: %v", err)
				}
			}
		})
	}
}

func missingIssuerCertificate(t *testing.T, base string, cross bool) tls.Certificate {
	t.Helper()
	issuer, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	server, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	ca := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: rand.Text()},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}
	leaf := &x509.Certificate{
		SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "127.0.0.1"},
		NotBefore: ca.NotBefore, NotAfter: ca.NotAfter, IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)},
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IssuingCertificateURL: []string{base + "/issuer.cer"}, OCSPServer: []string{base + "/ocsp"},
		CRLDistributionPoints: []string{base + "/issuer.crl"},
	}
	if cross {
		uri := asn1.RawValue{Class: asn1.ClassContextSpecific, Tag: 6, Bytes: []byte(base + "/cross.cer")}
		points, err := asn1.Marshal(struct {
			SyncDeltaTime int
			Names         [][]asn1.RawValue
		}{3600, [][]asn1.RawValue{{uri}}})
		if err != nil {
			t.Fatal(err)
		}
		leaf.ExtraExtensions = []pkix.Extension{{Id: asn1.ObjectIdentifier{1, 3, 6, 1, 4, 1, 311, 10, 9, 1}, Value: points}}
	}
	der, err := x509.CreateCertificate(rand.Reader, leaf, ca, &server.PublicKey, issuer)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: server}
}
