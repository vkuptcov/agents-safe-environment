package ompconfig

import (
	"os"
	"path/filepath"
	"testing"
)

func TestAuthEncryptDisabled(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		files map[string]string
		env   map[string]string
		want  bool
	}{
		{"nested false", map[string]string{"config.yml": "auth:\n  encrypt: false\n"}, nil, true},
		{"flat false", map[string]string{"config.yml": "\"auth.encrypt\": false\n"}, nil, true},
		{"nested true", map[string]string{"config.yml": "auth:\n  encrypt: true\n"}, nil, false},
		{"key missing", map[string]string{"config.yml": "other: 1\n"}, nil, false},
		{
			"auth without encrypt falls to flat",
			map[string]string{"config.yml": "auth:\n  x: 1\n\"auth.encrypt\": false\n"}, nil, true,
		},
		{
			"nested wins over flat",
			map[string]string{"config.yml": "auth:\n  encrypt: true\n\"auth.encrypt\": false\n"}, nil, false,
		},
		{"file missing", nil, nil, false},
		{"unparsable", map[string]string{"config.yml": "auth: [unclosed\n"}, nil, false},
		{"string false", map[string]string{"config.yml": "auth:\n  encrypt: \"false\"\n"}, nil, false},
		{"yaml only", map[string]string{"config.yaml": "auth:\n  encrypt: false\n"}, nil, true},
		{
			"yml wins when it exists",
			map[string]string{"config.yml": "other: 1\n", "config.yaml": "auth:\n  encrypt: false\n"}, nil, false,
		},
		{"env false over file true", map[string]string{"config.yml": "auth:\n  encrypt: true\n"},
			map[string]string{"OMP_AUTH_ENCRYPT": "false"}, true},
		{"env true over file false", map[string]string{"config.yml": "auth:\n  encrypt: false\n"},
			map[string]string{"OMP_AUTH_ENCRYPT": "true"}, false},
		{"env empty falls through", map[string]string{"config.yml": "auth:\n  encrypt: false\n"},
			map[string]string{"OMP_AUTH_ENCRYPT": ""}, true},
		{"dotenv 0", map[string]string{".env": "OMP_AUTH_ENCRYPT=0\n"}, nil, true},
		{
			"dotenv empty falls through",
			map[string]string{".env": "OMP_AUTH_ENCRYPT=\n", "config.yml": "auth:\n  encrypt: false\n"}, nil, true,
		},
		{"process env wins over dotenv", map[string]string{".env": "OMP_AUTH_ENCRYPT=0\n"},
			map[string]string{"OMP_AUTH_ENCRYPT": "1"}, false},
		{
			"dotenv true over file false",
			map[string]string{".env": "OMP_AUTH_ENCRYPT=yes\n", "config.yml": "auth:\n  encrypt: false\n"}, nil, false,
		},
		{"True is disabled", nil, map[string]string{"OMP_AUTH_ENCRYPT": "True"}, true},
		{"off is disabled", nil, map[string]string{"OMP_AUTH_ENCRYPT": "off"}, true},
		{"no is disabled", nil, map[string]string{"OMP_AUTH_ENCRYPT": "no"}, true},
	}
	for _, value := range []string{"1", "y", "Y", "true", "TRUE", "yes", "YES", "on", "ON"} {
		tests = append(tests, struct {
			name  string
			files map[string]string
			env   map[string]string
			want  bool
		}{"truthy " + value, map[string]string{"config.yml": "auth:\n  encrypt: false\n"},
			map[string]string{"OMP_AUTH_ENCRYPT": value}, false})
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			for name, content := range test.files {
				if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			lookup := func(key string) (string, bool) {
				value, found := test.env[key]
				return value, found
			}
			if got := AuthEncryptDisabled(dir, lookup); got != test.want {
				t.Fatalf("AuthEncryptDisabled = %v, want %v", got, test.want)
			}
		})
	}
}
