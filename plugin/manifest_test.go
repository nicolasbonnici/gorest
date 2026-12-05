package plugin

import "testing"

func TestManifestCheckCompatibility(t *testing.T) {
	tests := []struct {
		name    string
		rng     string
		core    string
		wantErr bool
	}{
		{"empty range accepts anything", "", "v0.1.0", false},
		{"dev core is always accepted", ">=0.8.0 <0.9.0", "dev", false},
		{"inside range", ">=0.8.0 <0.9.0", "v0.8.3", false},
		{"without v prefix", ">=0.8.0 <0.9.0", "0.8.3", false},
		{"below range", ">=0.8.0 <0.9.0", "v0.7.5", true},
		{"at upper bound", ">=0.8.0 <0.9.0", "v0.9.0", true},
		{"release candidate of the lower bound", ">=0.8.0 <0.9.0", "v0.8.0-rc.1", false},
		{"release candidate is still below the lower bound's predecessor", "<0.8.0", "v0.8.0-rc.1", true},
		{"exact match", "=0.8.1", "v0.8.1", false},
		{"bare version means exact", "0.8.1", "v0.8.2", true},
		{"greater than", ">0.8.0", "v0.8.0", true},
		{"less or equal", "<=0.8.0", "v0.8.0", false},
		{"malformed range", ">=eight", "v0.8.0", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := Manifest{GoREST: tt.rng}.CheckCompatibility(tt.core)
			if (err != nil) != tt.wantErr {
				t.Fatalf("CheckCompatibility(%q) with range %q: err=%v, wantErr=%v", tt.core, tt.rng, err, tt.wantErr)
			}
		})
	}
}
