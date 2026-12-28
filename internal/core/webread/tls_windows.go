//go:build windows

package webread

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/asn1"
	"errors"
	"syscall"
	"unsafe"
)

func serverTLS(host string) *tls.Config {
	return &tls.Config{
		MinVersion: tls.VersionTLS12, ServerName: host, NextProtos: []string{"http/1.1"},
		// The default Windows check can fetch a certificate-supplied URL.
		// Replace it in full, using the requested host even for IP literals.
		InsecureSkipVerify: true,
		VerifyConnection: func(state tls.ConnectionState) error {
			return verifyServer(host, state.PeerCertificates)
		},
	}
}

var errCrossCertificate = errors.New("cross-certificate distribution points not permitted")

// Windows supplies the trust anchor, never the final authorization. No sent
// certificate may reach its chain engine before the entire set is screened.
func verifyServer(host string, sent []*x509.Certificate) (err error) {
	untrusted := errors.New("certificate not trusted")
	if len(sent) == 0 || host == "" {
		return untrusted
	}
	for _, cert := range sent {
		for _, ext := range cert.Extensions {
			if ext.Id.Equal(asn1.ObjectIdentifier{1, 3, 6, 1, 4, 1, 311, 10, 9, 1}) {
				return errCrossCertificate
			}
		}
	}
	store, err := syscall.CertOpenStore(syscall.CERT_STORE_PROV_MEMORY, 0, 0, syscall.CERT_STORE_DEFER_CLOSE_UNTIL_LAST_FREE_FLAG, 0)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, syscall.CertCloseStore(store, 0)) }()
	var leaf *syscall.CertContext
	defer func() {
		if leaf != nil {
			err = errors.Join(err, syscall.CertFreeCertificateContext(leaf))
		}
	}()
	intermediates := x509.NewCertPool()
	for i, cert := range sent {
		c, err := syscall.CertCreateCertificateContext(syscall.X509_ASN_ENCODING, &cert.Raw[0], uint32(len(cert.Raw)))
		if err != nil {
			return err
		}
		var keep **syscall.CertContext
		if i == 0 {
			keep = &leaf
		} else {
			intermediates.AddCert(cert)
		}
		addErr := syscall.CertAddCertificateContextToStore(store, c, syscall.CERT_STORE_ADD_ALWAYS, keep)
		freeErr := syscall.CertFreeCertificateContext(c)
		if err := errors.Join(addErr, freeErr); err != nil {
			return err
		}
	}

	const disableAIA = 0x00002000            // CERT_CHAIN_DISABLE_AIA; no revocation retrieval flags
	usage := []byte("1.3.6.1.5.5.7.3.1\x00") // server authentication
	id := &usage[0]
	var para syscall.CertChainPara
	para.Size = uint32(unsafe.Sizeof(para))
	para.RequestedUsage.Usage = syscall.CertEnhKeyUsage{Length: 1, UsageIdentifiers: &id}
	var chain *syscall.CertChainContext
	if err := syscall.CertGetCertificateChain(0, leaf, nil, store, &para, disableAIA, 0, &chain); err != nil {
		return err
	}
	defer syscall.CertFreeCertificateChain(chain)
	if chain.TrustStatus.ErrorStatus != 0 || chain.ChainCount != 1 {
		return untrusted
	}
	simple := *chain.Chains
	if simple.NumElements == 0 {
		return untrusted
	}
	roots := x509.NewCertPool()
	elements := unsafe.Slice(simple.Elements, simple.NumElements)
	for i, element := range elements {
		c := element.CertContext
		// The chain owns its DER; Go's parsed certificates retain the bytes.
		der := append([]byte(nil), unsafe.Slice(c.EncodedCert, c.Length)...)
		cert, err := x509.ParseCertificate(der)
		if err != nil {
			return err
		}
		if i == len(elements)-1 {
			roots.AddCert(cert)
		} else if i != 0 {
			intermediates.AddCert(cert)
		}
	}
	_, err = sent[0].Verify(x509.VerifyOptions{DNSName: host, Roots: roots, Intermediates: intermediates})
	return err
}
