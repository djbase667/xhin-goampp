//go:build windows

package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeApacheConf(t *testing.T, root, rel, body string) {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func listenPorts(ls []apacheListen) []int {
	var out []int
	for _, l := range ls {
		out = append(out, l.port)
	}
	return out
}

// The Apache Lounge layout: SRVROOT define, mod_ssl and httpd-ssl.conf
// commented out by default and switched on by the user.
func apacheTestConf(root string, sslModule, sslInclude bool) string {
	mod, inc := "#", "#"
	if sslModule {
		mod = ""
	}
	if sslInclude {
		inc = ""
	}
	return strings.Join([]string{
		`Define SRVROOT "` + filepath.ToSlash(root) + `"`,
		`ServerRoot "${SRVROOT}"`,
		`Listen 80`,
		mod + `LoadModule ssl_module modules/mod_ssl.so`,
		inc + `Include conf/extra/httpd-ssl.conf`,
		`IncludeOptional conf/vhosts/*.conf`,
	}, "\n")
}

const apacheTestSSLConf = `
Listen 443
<VirtualHost _default_:443>
DocumentRoot "${SRVROOT}/htdocs"
SSLEngine on
</VirtualHost>
`

func TestApacheSSLListensEnabled(t *testing.T) {
	root := t.TempDir()
	writeApacheConf(t, root, "conf/httpd.conf", apacheTestConf(root, true, true))
	writeApacheConf(t, root, "conf/extra/httpd-ssl.conf", apacheTestSSLConf)

	got := listenPorts(apacheSSLListens(root))
	if len(got) != 1 || got[0] != 443 {
		t.Fatalf("ports = %v, want [443]", got)
	}
}

func TestApacheSSLListensModuleOff(t *testing.T) {
	root := t.TempDir()
	writeApacheConf(t, root, "conf/httpd.conf", apacheTestConf(root, false, true))
	writeApacheConf(t, root, "conf/extra/httpd-ssl.conf", apacheTestSSLConf)

	if got := apacheSSLListens(root); len(got) != 0 {
		t.Fatalf("ports = %v, want none without mod_ssl", listenPorts(got))
	}
}

func TestApacheSSLListensIncludeOff(t *testing.T) {
	root := t.TempDir()
	writeApacheConf(t, root, "conf/httpd.conf", apacheTestConf(root, true, false))
	writeApacheConf(t, root, "conf/extra/httpd-ssl.conf", apacheTestSSLConf)

	if got := apacheSSLListens(root); len(got) != 0 {
		t.Fatalf("ports = %v, want none when httpd-ssl.conf is not included", listenPorts(got))
	}
}

// A custom port only counts when a vhost on it turns SSLEngine on, or the
// Listen line names the https protocol. Plain HTTP on 8080 never counts.
func TestApacheSSLListensCustomPorts(t *testing.T) {
	root := t.TempDir()
	writeApacheConf(t, root, "conf/httpd.conf", apacheTestConf(root, true, false))
	writeApacheConf(t, root, "conf/vhosts/site.conf", `
Listen 8443
Listen 127.0.0.1:9443 https
Listen 8080
<VirtualHost *:8443>
SSLEngine on
</VirtualHost>
<VirtualHost *:8080>
</VirtualHost>
`)
	got := listenPorts(apacheSSLListens(root))
	if len(got) != 2 || got[0] != 8443 || got[1] != 9443 {
		t.Fatalf("ports = %v, want [8443 9443]", got)
	}
}

func TestSplitApacheAddr(t *testing.T) {
	cases := []struct {
		in   string
		host string
		port int
		ok   bool
	}{
		{"443", "", 443, true},
		{"0.0.0.0:443", "0.0.0.0", 443, true},
		{"[::]:443", "::", 443, true},
		{"_default_:443", "", 443, true},
		{"*:80", "*", 80, true},
		{"localhost", "", 0, false},
	}
	for _, c := range cases {
		host, port, ok := splitApacheAddr(c.in)
		if host != c.host || port != c.port || ok != c.ok {
			t.Errorf("splitApacheAddr(%q) = %q, %d, %v; want %q, %d, %v", c.in, host, port, ok, c.host, c.port, c.ok)
		}
	}
}
