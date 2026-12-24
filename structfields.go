package config

import (
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/go-viper/mapstructure/v2"
)

// structField is how one field of a struct is read: the only place that decides
// which keys it answers to, so that decoding and [UnmarshalSection] agree.
type structField struct {
	index int
	typ   reflect.Type
	// decoderKey is the key mapstructure looks the field up by.
	decoderKey string
	// names are the keys the field answers to, best first.
	names []string
	// flattened means the field's own fields belong to the struct holding it.
	flattened bool
	// squashed means mapstructure does that flattening itself.
	squashed bool
	// remain means the field collects what no other field reads.
	remain bool
	hidden bool
}

// structFields lists the fields of a struct that configuration can fill.
func structFields(t reflect.Type, keys keyCase) []structField {
	fields := make([]structField, 0, t.NumField())
	tagged := taggedNames(t, keys)

	for i := range t.NumField() {
		field := t.Field(i)

		mapTag, mapOpts := splitTag(field.Tag.Get("mapstructure"))
		if mapTag == "-" {
			continue
		}

		f := structField{
			index:      i,
			typ:        field.Type,
			decoderKey: mapTag,
			names:      tagNames(field),
			squashed:   mapOpts["squash"],
			remain:     mapOpts["remain"],
			hidden:     !field.IsExported(),
		}
		f.flattened = f.squashed || isFlattened(field, f.names)

		if f.hidden && (!field.Anonymous || !f.flattened) {
			continue
		}

		if mapTag == "" {
			f.decoderKey = field.Name

			// Another field's tag has the better claim to a name.
			if name := keys.key(field.Name); !tagged[name] || len(f.names) == 0 {
				f.names = append(f.names, name)
			}
		}

		fields = append(fields, f)
	}

	return fields
}

// tagNames returns the keys a field's tags name, most specific first.
func tagNames(field reflect.StructField) []string {
	var names []string

	for _, tag := range []string{"mapstructure", "yaml", "json"} {
		if name, _ := splitTag(field.Tag.Get(tag)); name != "" && name != "-" {
			names = append(names, name)
		}
	}

	return names
}

func taggedNames(t reflect.Type, keys keyCase) map[string]bool {
	tagged := map[string]bool{}

	for i := range t.NumField() {
		for _, name := range tagNames(t.Field(i)) {
			tagged[keys.key(name)] = true
		}
	}

	return tagged
}

// isFlattened reports whether a struct's fields belong to the struct holding it:
// it's marked inline, or it's embedded and no tag gives it a name.
func isFlattened(field reflect.StructField, names []string) bool {
	if deref(field.Type).Kind() != reflect.Struct {
		return false
	}

	return isInlined(field, "yaml") || isInlined(field, "json") || field.Anonymous && len(names) == 0
}

// keysRead collects the keys of values that a struct's fields read. walking holds
// the structs being flattened, so one that embeds itself ends.
func keysRead(t reflect.Type, values map[string]any, keys keyCase, walking ...reflect.Type) map[string]bool {
	read := map[string]bool{}

	t = deref(t)
	if t.Kind() != reflect.Struct || slices.Contains(walking, t) {
		return read
	}

	walking = append(walking, t)

	for _, f := range structFields(t, keys) {
		if f.flattened {
			maps.Copy(read, keysRead(f.typ, values, keys, walking...))
		} else if key, ok := f.find(values, keys); ok && !f.remain {
			read[key] = true
		}
	}

	return read
}

// flattensInto reports whether t's flattened fields lead back to target.
func flattensInto(t, target reflect.Type, keys keyCase, walking ...reflect.Type) bool {
	t = deref(t)
	if t == target {
		return true
	}

	if t.Kind() != reflect.Struct || slices.Contains(walking, t) {
		return false
	}

	walking = append(walking, t)

	return slices.ContainsFunc(structFields(t, keys), func(f structField) bool {
		return f.flattened && flattensInto(f.typ, target, keys, walking...)
	})
}

// find returns the key in values that a field reads.
func (f structField) find(values map[string]any, keys keyCase) (string, bool) {
	for _, name := range f.names {
		if _, ok := values[name]; ok {
			return name, true
		}

		for key := range values {
			if keys.key(key) == keys.key(name) {
				return key, true
			}
		}
	}

	return "", false
}

// structKeysHook hands mapstructure each struct's values under the exact keys it
// will look for, so that it never has to match a name itself.
func structKeysHook(keys keyCase) mapstructure.DecodeHookFuncValue {
	return func(from, to reflect.Value) (any, error) {
		if to.Kind() != reflect.Struct || decodesItself(to) {
			return from.Interface(), nil
		}

		values, ok := stringKeyed(from)
		if !ok {
			return from.Interface(), nil
		}

		s := structInput{keys: keys, values: values, out: map[string]any{}}

		return s.out, s.fill(to)
	}
}

type structInput struct {
	keys   keyCase
	values map[string]any
	out    map[string]any
}

func (s structInput) fill(to reflect.Value) error {
	fields := structFields(to.Type(), s.keys)

	for _, f := range fields {
		if f.flattened {
			continue
		}

		if key, ok := f.find(s.values, s.keys); ok && !f.remain {
			s.put(f.decoderKey, s.values[key])
		}

		if f.remain {
			s.putRest(to.Type())
		}
	}

	for _, f := range fields {
		if !f.flattened {
			continue
		}

		if err := s.flatten(to, f); err != nil {
			return err
		}
	}

	return nil
}

func (s structInput) put(key string, value any) {
	if _, taken := s.out[key]; !taken {
		s.out[key] = value
	}
}

func (s structInput) putRest(t reflect.Type) {
	read := keysRead(t, s.values, s.keys)

	for key, value := range s.values {
		if !read[key] {
			s.put(key, value)
		}
	}
}

// flatten fills a field whose own fields are read from the same values.
func (s structInput) flatten(to reflect.Value, f structField) error {
	field := to.Field(f.index)

	switch {
	case f.squashed:
		for field.Kind() == reflect.Pointer || field.Kind() == reflect.Interface {
			if field.IsNil() {
				field = reflect.Zero(deref(field.Type()))

				break
			}

			field = field.Elem()
		}

		if field.Kind() != reflect.Struct {
			return nil
		}

		return s.fill(field)

	case f.hidden:
		return s.decodeHidden(field)

	case flattensInto(f.typ, to.Type(), s.keys):
		// Decoding one inside the other would never end.
		return nil

	case len(keysRead(f.typ, s.values, s.keys)) > 0:
		s.put(f.decoderKey, s.values)
	}

	return nil
}

// decodeHidden decodes into an embedded struct of an unexported type. Its exported
// fields can be set, but mapstructure passes over the struct itself.
func (s structInput) decodeHidden(field reflect.Value) error {
	if field.Kind() == reflect.Pointer {
		field = field.Elem()
	}

	if !field.CanAddr() {
		return nil
	}

	target := reflect.NewAt(field.Type(), field.Addr().UnsafePointer())

	decoder, err := newDecoder(target.Interface(), s.keys)
	if err != nil {
		return err
	}

	return decoder.Decode(s.values)
}

func decodesItself(to reflect.Value) bool {
	if !to.CanAddr() {
		return false
	}

	_, ok := to.Addr().Interface().(mapstructure.Unmarshaler)

	return ok
}

// stringKeyed reads any map with string keys, which a source built in Go may hold
// as something other than map[string]any.
func stringKeyed(from reflect.Value) (map[string]any, bool) {
	if values, ok := asStringMap(from.Interface()); ok {
		return values, true
	}

	if from.Kind() != reflect.Map || from.Type().Key().Kind() != reflect.String {
		return nil, false
	}

	values := make(map[string]any, from.Len())
	for iter := from.MapRange(); iter.Next(); {
		values[iter.Key().String()] = iter.Value().Interface()
	}

	return values, true
}

func splitTag(tag string) (name string, opts map[string]bool) {
	parts := strings.Split(tag, ",")
	opts = map[string]bool{}

	for _, o := range parts[1:] {
		opts[o] = true
	}

	return parts[0], opts
}

func deref(t reflect.Type) reflect.Type {
	for t != nil && t.Kind() == reflect.Pointer {
		t = t.Elem()
	}

	return t
}

// isInlined reports whether a yaml or json tag marks the field as inlined into its
// parent, which mapstructure calls squash.
func isInlined(field reflect.StructField, tag string) bool {
	name, opts := splitTag(field.Tag.Get(tag))

	return opts["inline"] && name == ""
}
