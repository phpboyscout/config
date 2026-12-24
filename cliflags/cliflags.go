// Package cliflags contributes command-line flags to a [config.Store].
//
// It is separate from package config so that a library which only reads
// configuration does not build pflag.
package cliflags

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"reflect"
	"strings"

	"github.com/spf13/pflag"

	"gitlab.com/phpboyscout/go/config"
	"gitlab.com/phpboyscout/go/config/internal/keypath"
)

// backend contributes configuration from command-line flags.
type backend struct {
	flags *pflag.FlagSet
	// names maps flag names to configuration keys. A flag not listed here uses
	// its own name with dashes converted to dots.
	names map[string]string
}

func (b *backend) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, b.ID()) }

func (b *backend) LogValue() slog.Value { return slog.StringValue(b.ID()) }

// Option configures the flag backend.
type Option func(*backend)

// Bind maps a flag name to a configuration key, for the cases where the
// two differ.
func Bind(flagName, key string) Option {
	return func(b *backend) {
		if b.names == nil {
			b.names = map[string]string{}
		}

		b.names[flagName] = key
	}
}

// With appends a backend contributing the flags the user actually changed. Add
// it last: an explicit flag is the most deliberate input there is.
func With(flags *pflag.FlagSet, opts ...Option) config.StoreOption {
	return config.WithBackend(NewBackend(flags, opts...))
}

// NewBackend returns a backend contributing flags the user actually
// changed.
//
// Only changed flags contribute, and that is the whole point. Binding a flag
// regardless of whether it was set means its default silently masks
// configuration: the file says port 9090, nobody passed --port, and the
// effective value is the flag default of 8080. The user then has no way to
// discover why their configuration is being ignored.
func NewBackend(flags *pflag.FlagSet, opts ...Option) config.Backend {
	b := &backend{flags: flags}

	for _, opt := range opts {
		opt(b)
	}

	return b
}

func (b *backend) ID() string { return "flags" }

// Capabilities reports flags as readable but never writable: a flag lives for
// one invocation, so persisting to it is meaningless.
func (b *backend) Capabilities() config.Capabilities {
	return config.Capabilities{}
}

func (b *backend) Load(ctx context.Context, _ []config.Layer) ([]config.Layer, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	if b.flags == nil {
		return nil, nil
	}

	var layers []config.Layer

	b.flags.Visit(func(f *pflag.Flag) {
		// Visit only walks flags the user actually set, which is exactly the
		// filter this layer needs.
		key := b.keyFor(f.Name)
		if key == "" || keypath.HasBlankSegment(key) {
			return
		}

		layers = append(layers, config.Layer{
			Source: config.Source{Kind: config.SourceFlag, Name: "--" + f.Name, Writable: false},
			Values: keypath.Nest(key, b.value(f)),
		})
	})

	return layers, nil
}

func (b *backend) keyFor(name string) string {
	if mapped, ok := b.names[name]; ok {
		return mapped
	}

	return strings.ReplaceAll(name, "-", ".")
}

// value extracts a flag's value, keeping a repeatable flag a list or a map.
//
// String() renders a slice flag as "[a,b]" and a map flag as "[a=1]" for display,
// and storing that gives garbage rather than what the user passed. pflag exposes a
// slice's elements through SliceValue, but a map's only by the flag's type.
func (b *backend) value(f *pflag.Flag) any {
	if isPflagsOwn(f.Value) {
		switch f.Value.Type() {
		case "stringToString":
			held, _ := b.flags.GetStringToString(f.Name)

			return anyMap(held)
		case "stringToInt":
			held, _ := b.flags.GetStringToInt(f.Name)

			return anyMap(held)
		case "stringToInt64":
			held, _ := b.flags.GetStringToInt64(f.Name)

			return anyMap(held)
		}
	}

	if sv, ok := f.Value.(pflag.SliceValue); ok {
		items := sv.GetSlice()

		out := make([]any, len(items))
		for i, item := range items {
			out[i] = item
		}

		return out
	}

	return f.Value.String()
}

// isPflagsOwn reports whether pflag defines value's type. Asked for the map in a
// caller's own flag that only borrows a type's name, pflag panics.
func isPflagsOwn(value pflag.Value) bool {
	typ := reflect.TypeOf(value)
	if typ.Kind() == reflect.Pointer {
		typ = typ.Elem()
	}

	return typ.PkgPath() == reflect.TypeFor[pflag.Flag]().PkgPath()
}

func anyMap[T any](held map[string]T) map[string]any {
	out := make(map[string]any, len(held))
	for key, value := range held {
		out[key] = value
	}

	return out
}
