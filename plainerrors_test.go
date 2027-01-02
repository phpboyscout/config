package config

import (
	"errors"
	"testing"
)

func TestYAMLProblem_LeavesOutWhatAnUnknownMessageQuotes(t *testing.T) {
	t.Parallel()

	got := yamlProblem(errors.New("yaml: line 3: cannot fold `sample\n`text` here")).Error()
	if want := "line 3: cannot fold here"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}
