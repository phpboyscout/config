package config

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSources_AreThoseLoadedOnceTheInnerStoreHasMoved(t *testing.T) {
	t.Parallel()

	inner := storeOver(t, WithFiles(OS(), fileHolding(t, "a: 1\n")))
	gone := Source{Kind: SourceFile, Name: "gone.yaml"}
	loaded := backendLayers{backend: Nested(inner, "inner"), layers: []Layer{{Source: gone}}}

	require.Equal(t, []Source{gone}, loaded.sources())
}

// vaulted is a sensitive source whose layer isn't named after it.
type vaulted struct{ accountable }

func (vaulted) Capabilities() Capabilities { return Capabilities{Sensitive: true} }

func (vaulted) Load(context.Context, []Layer) ([]Layer, error) {
	return []Layer{{Source: Source{Name: "secret/app"}, Values: map[string]any{"user": "u", "password": "p"}}}, nil
}

func TestSensitiveWithheld_NamesTheLayerTheKeyWasHiddenFrom(t *testing.T) {
	t.Parallel()

	s := storeOver(t, WithBackend(Filtered(vaulted{accountable{name: "vault"}}, Deny("password"))))

	require.Equal(t, "secret/app", s.state().sensitiveWithheld()["password"].Name)
}
