package version

import "testing"

func TestOutdated(t *testing.T) {
	defer func(before string) { Version = before }(Version)
	for _, test := range []struct {
		own, latest string
		outdated    bool
	}{
		{"1.0.1", "1.0.2", true}, {"1.0.9", "1.0.10", true}, {"1.9.0", "2.0.0", true}, {"dev", "1.0.0", true},
		{"1.0.2", "1.0.2", false}, {"1.0.2", "1.0.1", false}, {"1.0.10", "1.0.9", false}, {"1.0.2", "", false}, {"1.0.2", "next", false},
	} {
		if Version = test.own; Outdated(test.latest) != test.outdated {
			t.Errorf("%s with %q: want %v", test.own, test.latest, test.outdated)
		}
	}
}
