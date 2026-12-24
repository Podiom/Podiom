package autostart

import (
	"encoding/xml"
	"io"
	"strings"
	"testing"
)

func TestRenderPlistIsWellFormedXML(t *testing.T) {
	for _, tt := range []struct {
		name string
		opts Options
	}{
		{"ampersand in path", Options{PodiomdPath: "/Apps & Tools/podiomd"}},
		{"ampersand in home", Options{PodiomdPath: "/bin/podiomd", PodiomHome: "/Data & Docs"}},
		{"angle bracket", Options{PodiomdPath: "/Apps/<weird>/podiomd", PodiomHome: "/Data/<weird>"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			decoder := xml.NewDecoder(strings.NewReader(string(renderPlist(tt.opts, "/Users/test"))))
			for {
				if _, err := decoder.Token(); err != nil {
					if err == io.EOF {
						break
					}
					t.Fatal(err)
				}
			}
		})
	}
}

func TestRenderPlistContainsRequiredKeys(t *testing.T) {
	out := string(renderPlist(Options{PodiomdPath: "/usr/local/bin/podiomd"}, "/Users/test"))
	for _, want := range []string{
		"<key>Label</key><string>com.podiom.podiomd</string>",
		"<string>/usr/local/bin/podiomd</string>",
		"<key>RunAtLoad</key><true/>",
		"<key>KeepAlive</key><true/>",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("plist missing %q\n---\n%s", want, out)
		}
	}
	if strings.Contains(out, "StandardOutPath") || strings.Contains(out, "StandardErrorPath") {
		t.Errorf("plist should let podiomd own $PODIOM_HOME/logs:\n%s", out)
	}
	if strings.Contains(out, "EnvironmentVariables") {
		t.Errorf("plist should omit EnvironmentVariables when PodiomHome is empty:\n%s", out)
	}
}

func TestRenderPlistIncludesPodiomHomeWhenSet(t *testing.T) {
	out := string(renderPlist(Options{PodiomdPath: "/bin/podiomd", PodiomHome: "/data/podiom"}, "/home/x"))
	if !strings.Contains(out, "<key>EnvironmentVariables</key><dict><key>PODIOM_HOME</key><string>/data/podiom</string></dict>") {
		t.Errorf("plist missing PODIOM_HOME env dict:\n%s", out)
	}
}

func TestRenderUnitContent(t *testing.T) {
	out := renderUnit(Options{PodiomdPath: "/opt/podiomd"})
	for _, want := range []string{
		"Description=Podiom daemon",
		"ExecStart=/opt/podiomd",
		"Restart=always",
		"WantedBy=default.target",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("unit missing %q\n---\n%s", want, out)
		}
	}
	if strings.Contains(out, "Environment=") {
		t.Errorf("unit should omit PODIOM_HOME when unset:\n%s", out)
	}
}

func TestRenderUnitIncludesPodiomHomeWhenSet(t *testing.T) {
	for _, tc := range []struct {
		name string
		home string
		want string
	}{
		{name: "plain", home: "/srv/podiom", want: `/srv/podiom`},
		{name: "spaces and Unicode", home: "/srv/Podiom données", want: `/srv/Podiom données`},
		{name: "quote", home: `/srv/a"b`, want: `/srv/a\"b`},
		{name: "backslash", home: `/srv/a\b`, want: `/srv/a\\b`},
		{name: "percent", home: `/srv/100%h`, want: `/srv/100%%h`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := renderUnit(Options{PodiomdPath: "/opt/podiomd", PodiomHome: tc.home})
			want := `Environment="PODIOM_HOME=` + tc.want + `"`
			if !strings.Contains(out, "\n"+want+"\n") {
				t.Errorf("unit missing %q:\n%s", want, out)
			}
		})
	}
}
