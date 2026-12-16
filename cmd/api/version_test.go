package main

import "testing"

func TestResolveVersion(t *testing.T) {
	t.Parallel()

	env := func(vals map[string]string) func(string) string {
		return func(k string) string { return vals[k] }
	}

	tests := []struct {
		name  string
		build string
		env   map[string]string
		want  string
	}{
		{"build version wins", "1.2.3", map[string]string{"RENDER_GIT_COMMIT": "8305bebd2770"}, "1.2.3"},
		{"render commit shortened", "dev", map[string]string{"RENDER_GIT_COMMIT": "8305bebd2770b8d0c89dd2bcd0f6b73f9c6e0532"}, "8305beb"},
		{"generic commit", "dev", map[string]string{"GIT_COMMIT": "abc1234def"}, "abc1234"},
		{"render preferred over generic", "dev", map[string]string{"RENDER_GIT_COMMIT": "1111111aaa", "GIT_COMMIT": "2222222bbb"}, "1111111"},
		{"short sha kept as is", "dev", map[string]string{"RENDER_GIT_COMMIT": "abc"}, "abc"},
		{"whitespace ignored", "dev", map[string]string{"RENDER_GIT_COMMIT": "  "}, "dev"},
		{"empty build version", "", nil, "dev"},
		{"local build", "dev", nil, "dev"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := resolveVersion(tt.build, env(tt.env)); got != tt.want {
				t.Fatalf("resolveVersion(%q) = %q, want %q", tt.build, got, tt.want)
			}
		})
	}
}
