package database

import (
	"bytes"
	"testing"
)

func TestRedactingWriterRedactsUUIDs(t *testing.T) {
	tests := []struct {
		in, want string
	}{
		{"key=3f2a9c1e-1b2c-4d5e-8f90-a1b2c3d4e5f6: ok", "key=3f2a9c1e-****: ok"},
		{"id=3F2A9C1E-1B2C-4D5E-8F90-A1B2C3D4E5F6", "id=3F2A9C1E-****"},
		{"no secrets here", "no secrets here"},
		{"a 3f2a9c1e-1b2c-4d5e-8f90-a1b2c3d4e5f6 b 00000000-0000-0000-0000-000000000000", "a 3f2a9c1e-**** b 00000000-****"},
	}
	for _, tt := range tests {
		var buf bytes.Buffer
		if _, err := RedactingWriter(&buf).Write([]byte(tt.in)); err != nil {
			t.Fatalf("Write(%q) error: %v", tt.in, err)
		}
		if got := buf.String(); got != tt.want {
			t.Errorf("Write(%q) wrote %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestRedactingWriter(t *testing.T) {
	var buf bytes.Buffer
	in := []byte("key=3f2a9c1e-1b2c-4d5e-8f90-a1b2c3d4e5f6: logged\n")
	n, err := RedactingWriter(&buf).Write(in)
	if err != nil || n != len(in) {
		t.Fatalf("Write() = %d, %v, want %d, nil", n, err, len(in))
	}
	if got, want := buf.String(), "key=3f2a9c1e-****: logged\n"; got != want {
		t.Errorf("wrote %q, want %q", got, want)
	}
}
