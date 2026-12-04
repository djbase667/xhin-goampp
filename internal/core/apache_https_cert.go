//go:build windows

package core

import (
	"bytes"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Local HTTPS for Apache. Xhin GoAmpp keeps a small certificate authority of
// its own ("Xhin GoAmpp Local CA") and issues the localhost certificate from
// it, so trusting that one CA once in Windows also covers every certificate
// issued later (for example for project vhosts), without new browser
// warnings. Everything lives under <base>/conf/ssl, outside bin/apache, so an
// Apache update or reinstall never loses it.

const (
	localCAName         = "Xhin GoAmpp Local CA"
	httpsIncludeBegin   = "# >>> Xhin GoAmpp HTTPS include BEGIN <<<"
	httpsIncludeEnd     = "# <<< Xhin GoAmpp HTTPS include END >>>"
	caValidity          = 10 * 365 * 24 * time.Hour
	leafValidity        = 825 * 24 * time.Hour // the longest any browser accepts
	certRenewBefore     = 30 * 24 * time.Hour
	httpsDefaultPort    = 443
	httpsEnabledMarker  = "https-enabled"
	localhostCertPrefix = "localhost"
)

// localHTTPSNames are the names the localhost certificate covers.
var localHTTPSNames = []string{"localhost", "127.0.0.1", "::1"}

type localTLSPaths struct {
	dir, caCert, caKey, leafCert, leafKey, marker, apacheConf string
}

func tlsPaths(baseDir string) localTLSPaths {
	dir := filepath.Join(baseDir, "conf", "ssl")
	return localTLSPaths{
		dir:        dir,
		caCert:     filepath.Join(dir, "xhin-local-ca.crt"),
		caKey:      filepath.Join(dir, "xhin-local-ca.key"),
		leafCert:   filepath.Join(dir, localhostCertPrefix+".crt"),
		leafKey:    filepath.Join(dir, localhostCertPrefix+".key"),
		marker:     filepath.Join(dir, httpsEnabledMarker),
		apacheConf: filepath.Join(baseDir, "conf", "apache", "xhin-ssl.conf"),
	}
}

// ensureLocalCA loads the local CA, or creates a new one when it is missing,
// unreadable or about to expire. created reports a brand-new CA, which means
// any earlier "trust" in Windows no longer applies.
func ensureLocalCA(p localTLSPaths, now time.Time) (cert *x509.Certificate, key crypto.Signer, created bool, err error) {
	if c, k, lerr := loadCertKey(p.caCert, p.caKey); lerr == nil && c.IsCA && now.Add(certRenewBefore).Before(c.NotAfter) {
		return c, k, false, nil
	}
	if err := os.MkdirAll(p.dir, 0o755); err != nil {
		return nil, nil, false, err
	}
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, nil, false, err
	}
	tmpl := &x509.Certificate{
		SerialNumber:          newSerial(),
		Subject:               pkix.Name{CommonName: localCAName, Organization: []string{"Xhin GoAmpp"}},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(caValidity),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
		IsCA:                  true,
		MaxPathLenZero:        true,
		SubjectKeyId:          keyID(&priv.PublicKey),
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		return nil, nil, false, err
	}
	if err := writeCertKey(p.caCert, p.caKey, der, priv); err != nil {
		return nil, nil, false, err
	}
	cert, err = x509.ParseCertificate(der)
	return cert, priv, true, err
}

// ensureLeafCert keeps the existing localhost certificate when it was issued
// by ca, covers every name and is not close to expiry; otherwise it issues a
// new one. It reports whether a new certificate was written.
func ensureLeafCert(p localTLSPaths, ca *x509.Certificate, caKey crypto.Signer, names []string, now time.Time) (bool, error) {
	if c, _, err := loadCertKey(p.leafCert, p.leafKey); err == nil &&
		c.CheckSignatureFrom(ca) == nil &&
		now.Add(certRenewBefore).Before(c.NotAfter) &&
		certCovers(c, names) {
		return false, nil
	}
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return false, err
	}
	tmpl := &x509.Certificate{
		SerialNumber:   newSerial(),
		Subject:        pkix.Name{CommonName: names[0], Organization: []string{"Xhin GoAmpp"}},
		NotBefore:      now.Add(-time.Hour),
		NotAfter:       now.Add(leafValidity),
		KeyUsage:       x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:    []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		SubjectKeyId:   keyID(&priv.PublicKey),
		AuthorityKeyId: ca.SubjectKeyId,
	}
	for _, n := range names {
		if ip := net.ParseIP(n); ip != nil {
			tmpl.IPAddresses = append(tmpl.IPAddresses, ip)
		} else {
			tmpl.DNSNames = append(tmpl.DNSNames, n)
		}
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca, &priv.PublicKey, caKey)
	if err != nil {
		return false, err
	}
	return true, writeCertKey(p.leafCert, p.leafKey, der, priv)
}

func certCovers(c *x509.Certificate, names []string) bool {
	for _, n := range names {
		if ip := net.ParseIP(n); ip != nil {
			if !slices.ContainsFunc(c.IPAddresses, ip.Equal) {
				return false
			}
		} else if !slices.Contains(c.DNSNames, n) {
			return false
		}
	}
	return true
}

func newSerial() *big.Int {
	n, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	if err != nil {
		return big.NewInt(time.Now().UnixNano())
	}
	return n
}

func keyID(pub *rsa.PublicKey) []byte {
	sum := sha1.Sum(x509.MarshalPKCS1PublicKey(pub))
	return sum[:]
}

func writeCertKey(certPath, keyPath string, der []byte, key *rsa.PrivateKey) error {
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return err
	}
	if err := os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}), 0o600); err != nil {
		return err
	}
	return os.WriteFile(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o644)
}

func loadCertKey(certPath, keyPath string) (*x509.Certificate, crypto.Signer, error) {
	cert, err := loadCertPEM(certPath)
	if err != nil {
		return nil, nil, err
	}
	keyPEM, err := os.ReadFile(keyPath)
	if err != nil {
		return nil, nil, err
	}
	block, _ := pem.Decode(keyPEM)
	if block == nil {
		return nil, nil, errors.New("no PEM key in " + keyPath)
	}
	k, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, nil, err
	}
	signer, ok := k.(crypto.Signer)
	if !ok {
		return nil, nil, errors.New("unsupported key in " + keyPath)
	}
	// The key must belong to the certificate, or Apache refuses to start.
	if pub, ok := cert.PublicKey.(interface{ Equal(crypto.PublicKey) bool }); !ok || !pub.Equal(signer.Public()) {
		return nil, nil, errors.New("key does not match " + certPath)
	}
	return cert, signer, nil
}

func loadCertPEM(path string) (*x509.Certificate, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	block, _ := pem.Decode(data)
	if block == nil || block.Type != "CERTIFICATE" {
		return nil, errors.New("no PEM certificate in " + path)
	}
	return x509.ParseCertificate(block.Bytes)
}

// apacheSSLConfText is the HTTPS virtual host Xhin GoAmpp writes to
// conf/apache/xhin-ssl.conf. The PHP handler and <Directory> grants live at
// server level in httpd.conf, so this vhost inherits them.
func apacheSSLConfText(p localTLSPaths, docroot string) string {
	slash := func(s string) string { return strings.ReplaceAll(s, `\`, `/`) }
	var b strings.Builder
	b.WriteString("# Generated by Xhin GoAmpp (Apache menu > Enable HTTPS).\r\n")
	b.WriteString("# Rewritten every time HTTPS is enabled; disable HTTPS before editing by hand.\r\n\r\n")
	fmt.Fprintf(&b, "Listen %d\r\n", httpsDefaultPort)
	b.WriteString("SSLProtocol all -SSLv3 -TLSv1 -TLSv1.1\r\n")
	b.WriteString("SSLSessionCache \"shmcb:${SRVROOT}/logs/ssl_scache(512000)\"\r\n")
	b.WriteString("SSLSessionCacheTimeout 300\r\n\r\n")
	fmt.Fprintf(&b, "<VirtualHost _default_:%d>\r\n", httpsDefaultPort)
	fmt.Fprintf(&b, "    ServerName localhost:%d\r\n", httpsDefaultPort)
	fmt.Fprintf(&b, "    DocumentRoot \"%s\"\r\n", slash(docroot))
	b.WriteString("    SSLEngine on\r\n")
	fmt.Fprintf(&b, "    SSLCertificateFile \"%s\"\r\n", slash(p.leafCert))
	fmt.Fprintf(&b, "    SSLCertificateKeyFile \"%s\"\r\n", slash(p.leafKey))
	b.WriteString("</VirtualHost>\r\n")
	return b.String()
}

var (
	httpdSSLModRe     = regexp.MustCompile(`(?m)^[ \t]*#[ \t]*(LoadModule[ \t]+ssl_module[ \t]+modules/mod_ssl\.so)`)
	httpdShmcbModRe   = regexp.MustCompile(`(?m)^[ \t]*#[ \t]*(LoadModule[ \t]+socache_shmcb_module[ \t]+modules/mod_socache_shmcb\.so)`)
	httpdSSLActiveRe  = regexp.MustCompile(`(?m)^[ \t]*LoadModule[ \t]+ssl_module\b`)
	httpdShmcbActive  = regexp.MustCompile(`(?m)^[ \t]*LoadModule[ \t]+socache_shmcb_module\b`)
	httpsIncludeBlock = regexp.MustCompile(`(?s)\r?\n?` + regexp.QuoteMeta(httpsIncludeBegin) + `.*?` + regexp.QuoteMeta(httpsIncludeEnd) + `\r?\n?`)
)

// enableHTTPSInConf loads mod_ssl and mod_socache_shmcb and appends the
// managed Include block for the HTTPS config. It is idempotent.
func enableHTTPSInConf(conf, sslConfPath string) string {
	conf = httpdSSLModRe.ReplaceAllString(conf, "$1")
	conf = httpdShmcbModRe.ReplaceAllString(conf, "$1")
	conf = disableHTTPSInConf(conf)

	var block bytes.Buffer
	block.WriteString("\r\n" + httpsIncludeBegin + "\r\n")
	if !httpdSSLActiveRe.MatchString(conf) {
		block.WriteString("LoadModule ssl_module modules/mod_ssl.so\r\n")
	}
	if !httpdShmcbActive.MatchString(conf) {
		block.WriteString("LoadModule socache_shmcb_module modules/mod_socache_shmcb.so\r\n")
	}
	fmt.Fprintf(&block, "Include \"%s\"\r\n", strings.ReplaceAll(sslConfPath, `\`, `/`))
	block.WriteString(httpsIncludeEnd + "\r\n")

	if !strings.HasSuffix(conf, "\n") {
		conf += "\r\n"
	}
	return conf + strings.TrimPrefix(block.String(), "\r\n")
}

// disableHTTPSInConf removes the managed Include block. The modules stay
// loaded: without a Listen 443 they serve nothing.
func disableHTTPSInConf(conf string) string {
	return httpsIncludeBlock.ReplaceAllStringFunc(conf, func(m string) string {
		if strings.HasPrefix(m, "\r\n") || strings.HasPrefix(m, "\n") {
			return "\r\n"
		}
		return ""
	})
}

func httpsManagedInConf(conf string) bool {
	return strings.Contains(conf, httpsIncludeBegin)
}
