package deps

import "testing"

func TestCompareVersions(t *testing.T) {
	// each row is strictly ascending
	chains := [][]string{
		{"1.9", "1.10", "1.11"},
		{"1.0-alpha01", "1.0-alpha02", "1.0-beta01", "1.0-rc01", "1.0-rc02", "1.0", "1.0.1", "1.1-alpha01"},
		{"1.0-SNAPSHOT", "1.0-alpha01"},
		{"1.0.0-rc1", "1.0.0"},
		{"2.3.0-Beta1", "2.3.0-RC", "2.3.0", "2.3.1"},
		{"1.0", "1.0-sp1", "1.0.1"},
		{"1.2", "1.2.1"},
		{"1.0.0.1", "1.0.1"},
		{"1.5.0-alpha04", "1.5.0"},
		{"1.4.0", "1.5.0-alpha04"},
		{"20250516123456789012", "20250517123456789012"},
	}
	for _, ch := range chains {
		for i := 0; i < len(ch); i++ {
			for j := 0; j < len(ch); j++ {
				got := CompareVersions(ch[i], ch[j])
				want := 0
				if i < j {
					want = -1
				} else if i > j {
					want = 1
				}
				if got != want {
					t.Errorf("CompareVersions(%q, %q) = %d, want %d", ch[i], ch[j], got, want)
				}
			}
		}
	}
	equal := [][2]string{{"1.0", "1.0"}, {"1.0", "1.0.0"}, {"1.0.0", "1"}, {"1.0-RC1", "1.0-rc1"}, {"1.0.Final", "1.0.final"}}
	for _, e := range equal {
		if CompareVersions(e[0], e[1]) != 0 || CompareVersions(e[1], e[0]) != 0 {
			t.Errorf("CompareVersions(%q, %q) should be 0", e[0], e[1])
		}
	}
}

func TestCleanVersion(t *testing.T) {
	for in, want := range map[string]string{
		"1.0": "1.0", "[1.0,2.0)": "1.0", "(,2.0]": "2.0", "[1.5]": "1.5", "${x}": "", " 1.2 ": "1.2",
	} {
		if got := cleanVersion(in); got != want {
			t.Errorf("cleanVersion(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestParseCoord(t *testing.T) {
	c, ok := ParseCoord("androidx.core:core-ktx:1.13.0")
	if !ok || c != (Coord{"androidx.core", "core-ktx", "1.13.0"}) {
		t.Errorf("got %+v %v", c, ok)
	}
	c, ok = ParseCoord("a:b:1.0:sources@jar")
	if !ok || c.Version != "1.0" {
		t.Errorf("classifier: %+v %v", c, ok)
	}
	if c, _ = ParseCoord("a:b"); c.Version != "" {
		t.Errorf("no version: %+v", c)
	}
	if _, ok = ParseCoord("nonsense"); ok {
		t.Error("expected failure")
	}
}
