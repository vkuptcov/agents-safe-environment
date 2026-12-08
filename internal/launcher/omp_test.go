package launcher

import (
	"reflect"
	"testing"
)

func TestOMPCommand(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		configured, invocation, want []string
	}{
		"configured then invocation": {
			[]string{"--model", "a"}, []string{"-p", "hi"},
			[]string{"/opt/agents-safe/omp/bin/omp", "--model", "a", "-p", "hi"},
		},
		"empty": {nil, nil, []string{"/opt/agents-safe/omp/bin/omp"}},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if got := OMPCommand(test.configured, test.invocation); !reflect.DeepEqual(got, test.want) {
				t.Fatalf("OMPCommand() = %#v, want %#v", got, test.want)
			}
		})
	}
}
