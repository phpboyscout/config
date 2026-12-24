package config

import (
	"maps"
	"reflect"
	"slices"
	"strings"

	"gitlab.com/phpboyscout/go/errors"
)

// ErrEmptySchema is returned when schema construction produced no fields. A
// schema that constrains nothing would validate everything, which is worse
// than having none: the caller believes their configuration is checked.
var ErrEmptySchema = errors.NewSentinel("config.empty_schema", "config: schema has no fields defined")

// StructSchema is a schema derived from Go struct tags — the ergonomic front
// end for declaring configuration, and one implementation of [Schema].
//
// Its vocabulary is deliberately small: a coarse type, required, enum and
// unknown-key detection. Richer constraints are what a JSON Schema document
// expresses, and `config-schema` supplies that without this module growing a
// dialect of its own.
type StructSchema struct {
	fields map[string]FieldSchema
	// exact is fields with untagged struct names as written, for a
	// case-sensitive Store. Both are built at construction, so one cached
	// schema serves a Store of either mode.
	exact  map[string]FieldSchema
	strict bool
}

// FieldSchema describes a single configuration field.
type FieldSchema struct {
	// Type is the expected Go type: "string", "int", "float64", "bool", "duration".
	Type string
	// Required means the key must be present; a blank string counts as absent.
	Required bool
	// Description is the field's description tag. Validation does not read it;
	// it is there for tools that render the schema through [StructSchema.Fields].
	Description string
	// Default is the field's default tag, for documentation only. Nothing
	// injects it; supply defaults as an embedded layer instead.
	Default any
	// Enum restricts the field to a set of allowed values.
	Enum []any
}

// SchemaOption configures schema construction.
type SchemaOption func(*schemaConfig)

type schemaConfig struct {
	fields map[string]FieldSchema
	exact  map[string]FieldSchema
	strict bool
}

// WithStrictMode treats unknown keys as errors instead of warnings.
func WithStrictMode() SchemaOption {
	return func(c *schemaConfig) {
		c.strict = true
	}
}

// WithStructSchema derives a schema from a tagged Go struct.
// Supported tags: `config:"key" validate:"required" enum:"a,b,c" default:"value"`.
func WithStructSchema(v any) SchemaOption {
	return func(c *schemaConfig) {
		maps.Copy(c.fields, parseStructTags(reflect.TypeOf(v), "", keysFolded))
		maps.Copy(c.exact, parseStructTags(reflect.TypeOf(v), "", keysExact))
	}
}

// NewSchema derives a schema from struct tags.
//
// It returns the concrete [StructSchema] rather than the [Schema] interface,
// because a caller often wants Fields. It satisfies Schema, so it can be handed
// to [WithSchema], [WithSchemaAt] or [View.Validate] wherever a schema is asked
// for — a tag-derived schema is one kind of schema, not a separate concept.
func NewSchema(opts ...SchemaOption) (*StructSchema, error) {
	cfg := &schemaConfig{
		fields: make(map[string]FieldSchema),
		exact:  make(map[string]FieldSchema),
	}

	for _, opt := range opts {
		opt(cfg)
	}

	if len(cfg.fields) == 0 {
		return nil, ErrEmptySchema
	}

	return &StructSchema{
		fields: cfg.fields,
		exact:  cfg.exact,
		strict: cfg.strict,
	}, nil
}

// Fields returns the schema field definitions.
func (s *StructSchema) Fields() map[string]FieldSchema {
	return s.fields
}

// parseStructTags walks a struct type and extracts schema fields from tags.
// walking holds the types on the way here, so one that leads back to itself ends.
func parseStructTags(t reflect.Type, prefix string, keys keyCase, walking ...reflect.Type) map[string]FieldSchema {
	t = pointedTo(t)

	fields := make(map[string]FieldSchema)
	if slices.Contains(walking, t) {
		return fields
	}

	walking = append(walking, t)

	for _, f := range reflect.VisibleFields(t) {
		configKey := f.Tag.Get("config")
		if configKey == "" || configKey == "-" {
			maps.Copy(fields, parseUntaggedStruct(f, prefix, keys, walking))

			continue
		}

		if prefix != "" && !strings.Contains(configKey, ".") {
			configKey = joinPath(prefix, configKey)
		}

		fields[configKey] = buildFieldSchema(f)
	}

	return fields
}

// parseUntaggedStruct reads a struct field that has no config tag as a section
// named for the field, or as part of its parent when embedded.
func parseUntaggedStruct(f reflect.StructField, prefix string, keys keyCase, walking []reflect.Type) map[string]FieldSchema {
	if pointedTo(f.Type).Kind() != reflect.Struct {
		return nil
	}

	if !f.Anonymous {
		prefix = joinPath(prefix, keys.key(f.Name))
	}

	return parseStructTags(f.Type, prefix, keys, walking...)
}

func pointedTo(t reflect.Type) reflect.Type {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}

	return t
}

// buildFieldSchema constructs a FieldSchema from struct field tags.
func buildFieldSchema(f reflect.StructField) FieldSchema {
	field := FieldSchema{
		Type:        goTypeToSchemaType(f.Type),
		Description: f.Tag.Get("description"),
	}

	if validate := f.Tag.Get("validate"); validate != "" {
		for v := range strings.SplitSeq(validate, ",") {
			if v == "required" {
				field.Required = true
			}
		}
	}

	if enumTag := f.Tag.Get("enum"); enumTag != "" {
		for v := range strings.SplitSeq(enumTag, ",") {
			field.Enum = append(field.Enum, v)
		}
	}

	if def := f.Tag.Get("default"); def != "" {
		field.Default = def
	}

	return field
}

func goTypeToSchemaType(t reflect.Type) string {
	switch t.Kind() {
	case reflect.String:
		return "string"
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		if t.String() == "time.Duration" {
			return "duration"
		}

		return "int"
	case reflect.Float32, reflect.Float64:
		return "float64"
	case reflect.Bool:
		return "bool"
	default:
		// Anything a schema cannot describe more precisely is treated as a
		// string, which is what the accessors will coerce it through anyway.
		return "string"
	}
}

// fieldsIn returns the fields as a Store of the given mode names them.
func (s *StructSchema) fieldsIn(keys keyCase) map[string]FieldSchema {
	if keys.exact() {
		return s.exact
	}

	return s.fields
}
