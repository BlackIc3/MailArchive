package providers

import "testing"

func TestByEmail(t *testing.T) {
	cases := map[string]string{
		"max@gmx.de":          "gmx",
		"Max@GMX.NET":         "gmx",
		"erika@web.de":        "webde",
		"kunde@online.de":     "1und1",
		"x@t-online.de":       "tonline",
		"someone@example.org": "",
		"broken":              "",
	}
	for email, want := range cases {
		p, ok := ByEmail(email)
		if want == "" {
			if ok {
				t.Errorf("%s: expected no preset, got %s", email, p.ID)
			}
			continue
		}
		if !ok || p.ID != want {
			t.Errorf("%s: want %s, got %q (ok=%v)", email, want, p.ID, ok)
		}
	}
}

func TestPresetsHaveDefaults(t *testing.T) {
	for _, p := range All() {
		if p.Host == "" || p.Port == 0 || p.StartConns == 0 || p.MaxConns < p.StartConns {
			t.Errorf("preset %s incomplete: %+v", p.ID, p)
		}
	}
	if _, ok := ByID("1und1"); !ok {
		t.Error("1&1 preset missing")
	}
}
