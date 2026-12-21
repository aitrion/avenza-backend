package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestRunValidatesArguments(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		wantErr string
	}{
		{"no command", nil, "unknown or missing command"},
		{"unknown command", []string{"drop-database"}, "unknown or missing command"},
		{"missing email", []string{"create-super-admin", "--name", "Admin"}, "--email"},
		{"display-name email", []string{"create-super-admin", "--email", "Admin <a@example.com>", "--name", "Admin"}, "--email"},
		{"missing name", []string{"create-super-admin", "--email", "a@example.com"}, "--name"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out, errOut bytes.Buffer
			err := run(tt.args, &out, &errOut)
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("err = %v, want %q", err, tt.wantErr)
			}
		})
	}
}
