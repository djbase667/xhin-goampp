//go:build windows

package core

import (
	"crypto/x509"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLocalCertificates(t *testing.T) {
	base := t.TempDir()
	p := tlsPaths(base)
	now := time.Now()

	ca, caKey, created, err := ensureLocalCA(p, now)
	if err != nil || !created {
		t.Fatalf("ensureLocalCA: created=%v err=%v", created, err)
	}
	if !ca.IsCA || ca.Subject.CommonName != localCAName {
		t.Fatalf("CA = %+v", ca.Subject)
	}
	issued, err := ensureLeafCert(p, ca, caKey, localHTTPSNames, now)
	if err != nil || !issued {
		t.Fatalf("ensureLeafCert: issued=%v err=%v", issued, err)
	}

	leaf, _, err := loadCertKey(p.leafCert, p.leafKey)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(ca)
	for _, name := range []string{"localhost", "127.0.0.1", "::1"} {
		if _, err := leaf.Verify(x509.VerifyOptions{DNSName: name, Roots: pool, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}); err != nil {
			t.Errorf("leaf does not verify for %s: %v", name, err)
		}
	}

	// A second run reuses both: re-trusting the CA must never be needed.
	ca2, caKey2, created, err := ensureLocalCA(p, now)
	if err != nil || created || !ca2.Equal(ca) {
		t.Fatalf("CA not reused: created=%v err=%v", created, err)
	}
	if issued, err := ensureLeafCert(p, ca2, caKey2, localHTTPSNames, now); err != nil || issued {
		t.Fatalf("leaf not reused: issued=%v err=%v", issued, err)
	}

	// A new name forces a new leaf from the same CA.
	if issued, err := ensureLeafCert(p, ca2, caKey2, append(localHTTPSNames, "shop.test"), now); err != nil || !issued {
		t.Fatalf("leaf not reissued for a new name: issued=%v err=%v", issued, err)
	}
	// Close to expiry, the leaf is renewed.
	if issued, err := ensureLeafCert(p, ca2, caKey2, append(localHTTPSNames, "shop.test"), now.Add(leafValidity)); err != nil || !issued {
		t.Fatalf("leaf not renewed near expiry: issued=%v err=%v", issued, err)
	}
}

const httpdConfSample = "Define SRVROOT \"C:/xhingoampp/bin/apache\"\r\n" +
	"ServerRoot \"${SRVROOT}\"\r\n" +
	"Listen 80\r\n" +
	"#LoadModule socache_shmcb_module modules/mod_socache_shmcb.so\r\n" +
	"#LoadModule ssl_module modules/mod_ssl.so\r\n" +
	"# >>> Xhin GoAmpp vhost include BEGIN <<<\r\n" +
	"Include \"C:/xhingoampp/conf/apache/vhosts.conf\"\r\n" +
	"# <<< Xhin GoAmpp vhost include END >>>\r\n"

func TestEnableDisableHTTPSInConf(t *testing.T) {
	sslConf := `C:\xhingoampp\conf\apache\xhin-ssl.conf`
	on := enableHTTPSInConf(httpdConfSample, sslConf)

	for _, want := range []string{
		"\r\nLoadModule ssl_module modules/mod_ssl.so\r\n",
		"\r\nLoadModule socache_shmcb_module modules/mod_socache_shmcb.so\r\n",
		httpsIncludeBegin,
		`Include "C:/xhingoampp/conf/apache/xhin-ssl.conf"`,
		"Xhin GoAmpp vhost include END",
	} {
		if !strings.Contains(on, want) {
			t.Errorf("enabled conf misses %q:\n%s", want, on)
		}
	}
	if strings.Count(on, "LoadModule ssl_module") != 1 {
		t.Errorf("ssl_module loaded more than once:\n%s", on)
	}
	if again := enableHTTPSInConf(on, sslConf); again != on {
		t.Errorf("enable is not idempotent:\n%s", again)
	}

	off := disableHTTPSInConf(on)
	if httpsManagedInConf(off) || strings.Contains(off, "xhin-ssl.conf") {
		t.Errorf("disable left the include behind:\n%s", off)
	}
	if !strings.Contains(off, "Xhin GoAmpp vhost include END") {
		t.Errorf("disable removed unrelated config:\n%s", off)
	}
}

// What Enable HTTPS writes must be what the SSL port detection recognises.
func TestEnabledHTTPSIsDetected(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "bin", "apache")
	p := tlsPaths(base)
	if err := os.MkdirAll(filepath.Join(root, "conf"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(p.apacheConf), 0o755); err != nil {
		t.Fatal(err)
	}
	conf := strings.ReplaceAll(httpdConfSample, "C:/xhingoampp/bin/apache", filepath.ToSlash(root))
	if err := os.WriteFile(filepath.Join(root, "conf", "httpd.conf"), []byte(enableHTTPSInConf(conf, p.apacheConf)), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p.apacheConf, []byte(apacheSSLConfText(p, filepath.Join(base, "www"))), 0o644); err != nil {
		t.Fatal(err)
	}
	got := listenPorts(apacheSSLListens(root))
	if len(got) != 1 || got[0] != httpsDefaultPort {
		t.Fatalf("detected ports = %v, want [%d]", got, httpsDefaultPort)
	}
}
