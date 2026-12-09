package ompconfig

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestReadDotEnv(t *testing.T) {
	t.Parallel()
	content := "# comment\n" +
		"\n" +
		"PLAIN=value\n" +
		"export EXPORTED=yes\n" +
		"  SPACED  =  padded value  \n" +
		"OLLAMA_HOST=\"localhost:11500\" # gpu\n" +
		"SINGLE='a b'\n" +
		"TICKS=`x y`\n" +
		"INLINE=abc # trailing\n" +
		"HASH=abc#notcomment\n" +
		"QUOTED_HASH=\"a # b\"\n" +
		"MISMATCH=\"abc'\n" +
		"EQUALS=a=b=c\n" +
		"EMPTY=\n" +
		"1BAD=x\n" +
		"BAD-KEY=x\n" +
		"no equals here\n"
	want := map[string]string{
		"PLAIN":       "value",
		"EXPORTED":    "yes",
		"SPACED":      "padded value",
		"OLLAMA_HOST": "localhost:11500",
		"SINGLE":      "a b",
		"TICKS":       "x y",
		"INLINE":      "abc",
		"HASH":        "abc#notcomment",
		"QUOTED_HASH": "a # b",
		"MISMATCH":    "\"abc'",
		"EQUALS":      "a=b=c",
		"EMPTY":       "",
	}
	path := filepath.Join(t.TempDir(), ".env")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := ReadDotEnv(path)
	if err != nil {
		t.Fatalf("ReadDotEnv error: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ReadDotEnv = %#v, want %#v", got, want)
	}
}

func TestReadDotEnvMissingFileIsEmpty(t *testing.T) {
	t.Parallel()
	got, err := ReadDotEnv(filepath.Join(t.TempDir(), "absent"))
	if err != nil || len(got) != 0 {
		t.Fatalf("ReadDotEnv = %#v, %v; want empty map, nil", got, err)
	}
}

func TestReadDotEnvDuplicateKeyLastLineWinsWithinFile(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), ".env")
	if err := os.WriteFile(path, []byte("A=1\nA=2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := ReadDotEnv(path)
	if err != nil || got["A"] != "2" {
		t.Fatalf("ReadDotEnv = %#v, %v", got, err)
	}
}
