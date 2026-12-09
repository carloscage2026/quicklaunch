package ntfs

import "testing"

func TestIsDriveRoot(t *testing.T) {
	tests := []struct {
		root string
		want bool
	}{
		{`C:\`, true},
		{`d:\`, true},
		{`Z:\`, true},
		{`C:`, false},
		{`C:/`, false},
		{`C:\Users`, false},
		{`C:\Users\`, false},
		{`\\server\share`, false},
		{`\\.\C:`, false},
		{`1:\`, false},
		{`é:\`, false},
		{`/`, false},
		{`/Volumes/Data`, false},
		{``, false},
	}
	for _, tt := range tests {
		if got := isDriveRoot(tt.root); got != tt.want {
			t.Errorf("isDriveRoot(%q) = %v, want %v", tt.root, got, tt.want)
		}
	}
}
