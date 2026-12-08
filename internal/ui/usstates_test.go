package ui

import (
	"regexp"
	"testing"
)

func TestUSStateName(t *testing.T) {
	tests := []struct {
		city string
		want string
	}{
		{"Ashburn, VA", "Virginia"},
		{"New York, NY", "New York"},
		{"Washington, DC", "District of Columbia"},
		{"Stockholm", ""},
		{"Toronto", ""},
		{"Adelaide", ""},
		{"Somewhere, XX", ""},
	}
	for _, tt := range tests {
		if got := usStateName(tt.city); got != tt.want {
			t.Errorf("usStateName(%q) = %q, want %q", tt.city, got, tt.want)
		}
	}
}

func TestSplitCityState(t *testing.T) {
	re := regexp.MustCompile(`^(.*),?\s+([A-Z]{2})$`)
	inputs := []string{
		"",
		"A",
		"VA",
		" VA",
		"\tNY",
		"\nCA",
		"Ashburn, VA",
		"Ashburn VA",
		"New York, NY",
		"New York,  NY",
		"Washington, DC",
		"Stockholm",
		"Stockholm, se",
		"Stockholm, S1",
		"Stockholm, SE ",
		"City, US",
		"Line1\nAshburn, VA",
		"Ashburn,\nVA",
		"Ashburn,\n\nVA",
		"Ashburn,\n VA",
		"Line1\nLine2\n VA",
	}
	for _, in := range inputs {
		gotCity, gotState := splitCityState(in)
		wantCity, wantState := in, ""
		if parts := re.FindStringSubmatch(in); len(parts) > 0 {
			wantCity, wantState = parts[1], parts[2]
		}
		if gotCity != wantCity || gotState != wantState {
			t.Errorf("splitCityState(%q) = (%q, %q), want (%q, %q)", in, gotCity, gotState, wantCity, wantState)
		}
	}
}
