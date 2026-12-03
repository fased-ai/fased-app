package localinstall

import "testing"

func TestParseWindowsTaskCSVRunning(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		raw  []byte
		want bool
	}{
		{
			name: "running",
			raw:  []byte("\"\\FasedApp-S-1-5-21-123\",\"N/A\",\"Running\"\r\n"),
			want: true,
		},
		{
			name: "running_with_bom_and_comma_in_name",
			raw:  append([]byte{0xEF, 0xBB, 0xBF}, []byte("\"\\FasedApp, S-1-5\",\"12/3/2026\",\"running \"\r\n")...),
			want: true,
		},
		{
			name: "ready",
			raw:  []byte("\"\\FasedApp-S-1-5-21-123\",\"N/A\",\"Ready\"\r\n"),
			want: false,
		},
		{
			name: "disabled",
			raw:  []byte("\"\\FasedApp-S-1-5-21-123\",\"N/A\",\"Disabled\"\r\n"),
			want: false,
		},
		{
			name: "empty",
			raw:  nil,
			want: false,
		},
		{
			name: "error_text",
			raw:  []byte("ERROR: The system cannot find the file specified.\r\n"),
			want: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := parseWindowsTaskCSVRunning(tc.raw); got != tc.want {
				t.Fatalf("parseWindowsTaskCSVRunning(%q) = %v, want %v", tc.raw, got, tc.want)
			}
		})
	}
}
