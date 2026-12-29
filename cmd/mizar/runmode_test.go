package main

import "testing"

func TestEffectiveRunMode(t *testing.T) {
	cases := []struct {
		name, modeFlag, cfg, goos, want string
		serve, gateway                  bool
	}{
		{"serve flag wins", "interactive", "gateway", "linux", "serve", true, false},
		{"gateway flag wins", "serve", "interactive", "linux", "gateway", false, true},
		{"mode flag over config", "gateway", "interactive", "windows", "gateway", false, false},
		{"config over platform default", "", "gateway", "windows", "gateway", false, false},
		{"windows default serve", "", "", "windows", "serve", false, false},
		{"linux default interactive", "", "", "linux", "interactive", false, false},
		{"mac default interactive", "", "", "darwin", "interactive", false, false},
		{"alias webui", "webui", "", "linux", "serve", false, false},
		{"alias cli", "cli", "", "windows", "interactive", false, false},
		{"canonical cli", "cli", "", "linux", "interactive", false, false},
		{"unknown mode falls to platform", "bogus", "", "windows", "serve", false, false},
		// gui：原生窗口外壳（Windows 用 WebView2 承载 Web UI）
		{"gui mode flag", "gui", "", "windows", "gui", false, false},
		{"gui alias desktop", "desktop", "", "windows", "gui", false, false},
		{"gui alias window", "window", "", "linux", "gui", false, false},
		{"gui from config", "", "gui", "windows", "gui", false, false},
		{"serve flag wins over gui", "gui", "", "windows", "serve", true, false},
		{"gateway flag wins over gui", "gui", "gui", "windows", "gateway", false, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := effectiveRunMode(c.modeFlag, c.cfg, c.goos, c.serve, c.gateway)
			if got != c.want {
				t.Fatalf("effectiveRunMode(%q,%q,%q,%v,%v) = %q, want %q", c.modeFlag, c.cfg, c.goos, c.serve, c.gateway, got, c.want)
			}
		})
	}
}

func TestNormalizeRunMode(t *testing.T) {
	for in, want := range map[string]string{
		"SERVE": "serve", " server ": "serve", "web": "serve", "WebUI": "serve",
		"GW": "gateway", "Gateway": "gateway",
		"cli": "interactive", "tui": "interactive", "CLI": "interactive", "terminal": "interactive",
		"gui": "gui", "GUI": "gui", " desktop ": "gui", "window": "gui", "app": "gui",
		"": "", "unknown": "",
	} {
		if got := normalizeRunMode(in); got != want {
			t.Errorf("normalizeRunMode(%q) = %q, want %q", in, got, want)
		}
	}
}
