package termbg

import "testing"

func TestApplyHonorsOverrideAndColorFGBG(t *testing.T) {
	cases := []struct {
		name string
		dark string
		fgbg string
		want bool
	}{
		{"explicit dark", "1", "0;15", true},
		{"explicit light", "0", "15;0", false},
		{"named dark", "dark", "", true},
		{"named light", "light", "", false},
		{"colorfgbg light", "", "0;15", false},
		{"colorfgbg dark", "", "15;0", true},
		{"colorfgbg mid light", "", "0;7", false},
		{"colorfgbg bright dark", "", "0;8", true},
		{"invalid falls back dark", "", "not-a-color", true},
		{"out of range falls back dark", "", "0;42", true},
		{"empty falls back dark", "", "", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("PROMPTHELM_DARK_BACKGROUND", tc.dark)
			t.Setenv("COLORFGBG", tc.fgbg)
			if got := Apply(); got != tc.want {
				t.Fatalf("Apply()=%v want %v", got, tc.want)
			}
		})
	}
}
