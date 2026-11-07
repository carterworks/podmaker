package buildinfo

import "testing"

func TestVersionString(t *testing.T) {
	originalVersion, originalCommit := Version, Commit
	t.Cleanup(func() {
		Version, Commit = originalVersion, originalCommit
	})

	tests := []struct {
		name    string
		version string
		commit  string
		want    string
	}{
		{"default", "dev", "", "dev"},
		{"release tag", "v1.2.3", "", "v1.2.3"},
		{"full commit in version", "0123456789abcdef0123456789abcdef01234567", "", "0123456"},
		{"fallback to commit", "dev", "fedcba9876543210fedcba9876543210fedcba98", "fedcba9"},
		{"short commit fallback", "dev", "abc1234", "abc1234"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			Version, Commit = tt.version, tt.commit
			if got := VersionString(); got != tt.want {
				t.Fatalf("VersionString() = %q, want %q", got, tt.want)
			}
		})
	}
}
