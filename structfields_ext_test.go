package config_test

import (
	"context"
	"reflect"
	"slices"
	"strings"
	"testing"

	"gitlab.com/phpboyscout/go/config"
)

type Zoned struct {
	Zone string `yaml:"zone_name"`
}

type hidden struct {
	Tier string `yaml:"tier_name"`
}

type login struct {
	User string `yaml:"user_name"`
}

type Itself struct {
	*Itself
	Port  int
	Child *Itself
}

type Ping struct {
	*Pong
	A int
}

type Pong struct {
	*Ping
	B int
}

type taggedName struct {
	DB login `mapstructure:"dbConfig"`
}

type embeds struct{ Zoned }

type embedsPointer struct{ *Zoned }

type embedsHidden struct{ hidden }

type inlinesNamed struct {
	Where Zoned `yaml:",inline"`
}

type embedsNamed struct {
	Zoned `yaml:"common"`
}

type squashes struct {
	Where Zoned `mapstructure:",squash"`
}

type swaps struct {
	Host string `yaml:"name"`
	Name string `yaml:"host"`
}

type claims struct {
	Host  string `yaml:"name"`
	Other string `mapstructure:"host"`
}

type inLists struct {
	Items []login
	ByKey map[string]login
}

type keepsRest struct {
	Zoned
	Name string         `yaml:"called"`
	Rest map[string]any `mapstructure:",remain"`
}

type leavesOut struct {
	Skip string         `mapstructure:"-" yaml:"skip"`
	_    string         `yaml:"hush"`
	Rest map[string]any `mapstructure:",remain"`
}

type Level string

type embedsText struct{ Level }

type inlinesJSON struct {
	Where Zoned `json:",inline"`
}

type inlinesWithName struct {
	Where Zoned `yaml:",inline" json:"where"`
}

type twoEmbedded struct {
	Zoned
	hidden
}

type Upwards struct {
	Name   string
	Parent *holdsUpwards
}

type holdsUpwards struct{ Upwards }

type embedsLoop struct {
	*Itself
	Rest map[string]any `mapstructure:",remain"`
}

type embedsEmbedding struct{ Embedding }

type Embedding struct{ Zoned }

type sharesAName struct {
	Port  int
	Inner struct{ Port int }
}

type Titled struct {
	Name string `yaml:"name"`
}

type ownFieldFirst struct {
	Titled `mapstructure:",squash"`
	Name   string `yaml:"title"`
}

type squashesPointer struct {
	*Zoned `mapstructure:",squash"`
}

type embedsHiddenPointer struct {
	*hidden
	Port int
}

type tagAndName struct {
	Host string `json:"db_host"`
}

type threeTags struct {
	Host string `mapstructure:"first" yaml:"second" json:"third"`
}

type claimsInCapitals struct {
	Host  string `yaml:"name"`
	Other string `yaml:"Host"`
}

type untagged struct{ Tier string }

type embedsUntagged struct{ untagged }

type namedAndInline struct {
	Where Zoned `yaml:"where,inline"`
}

func TestUnmarshal_StructTagShapes(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		src  string
		want any
	}{
		"a tag with capitals":            {"s: {dbConfig: {user_name: bob}}", taggedName{login{"bob"}}},
		"embedded":                       {"s: {zone_name: z1}", embeds{Zoned{"z1"}}},
		"embedded pointer":               {"s: {zone_name: z1}", embedsPointer{&Zoned{"z1"}}},
		"embedded pointer, nothing set":  {"s: {other: z1}", embedsPointer{}},
		"embedded, unexported":           {"s: {tier_name: t1}", embedsHidden{hidden{"t1"}}},
		"inlined by name":                {"s: {zone_name: z1}", inlinesNamed{Zoned{"z1"}}},
		"squashed by name":               {"s: {zone_name: z1}", squashes{Zoned{"z1"}}},
		"embedded with a name":           {"s: {zone_name: flat, common: {zone_name: nested}}", embedsNamed{Zoned{"nested"}}},
		"tags that swap names":           {"s: {name: N, host: H}", swaps{Host: "N", Name: "H"}},
		"one of two swapped":             {"s: {host: H}", swaps{Name: "H"}},
		"a name another field's tag has": {"s: {host: H}", claims{Other: "H"}},
		"in lists and maps": {
			"s: {items: [{user_name: a}, {user_name: b}], bykey: {k: {user_name: c}}}",
			inLists{[]login{{"a"}, {"b"}}, map[string]login{"k": {"c"}}},
		},
		"one section for a list": {"s: {items: {user_name: a}}", inLists{Items: []login{{"a"}}}},
		"what is left over": {
			"s: {zone_name: z1, called: n, extra: 1}",
			keepsRest{Zoned{"z1"}, "n", map[string]any{"extra": 1}},
		},
		"a field name beside its tag": {"s: {host: H}", tagAndName{"H"}},
		"embed each other":            {"s: {a: 1, b: 2}", Ping{A: 1}},
		"left out": {
			"s: {skip: a, hush: b}",
			leavesOut{Rest: map[string]any{"skip": "a", "hush": "b"}},
		},
		"beside a key that is not text": {"s: {items: [{8080: x, user_name: a}]}", inLists{Items: []login{{"a"}}}},
		"embedded text":                 {"s: {level: high}", embedsText{"high"}},
		"inlined by a json tag":         {"s: {zone_name: z1}", inlinesJSON{Zoned{"z1"}}},
		"inlined, named by another tag": {"s: {zone_name: z1, where: text}", inlinesWithName{Zoned{"z1"}}},
		"two embedded":                  {"s: {zone_name: z1, tier_name: t1}", twoEmbedded{Zoned{"z1"}, hidden{"t1"}}},
		"embedded, pointing back":       {"s: {name: n}", holdsUpwards{Upwards{Name: "n"}}},
		"embedded two deep":             {"s: {zone_name: z1}", embedsEmbedding{Embedding{Zoned{"z1"}}}},
		"embeds what embeds itself":     {"s: {port: 1, other: 2}", embedsLoop{&Itself{Port: 1}, map[string]any{"other": 2}}},
		"a name its struct also has":    {"s: {port: 1}", sharesAName{Port: 1}},
		"squashed pointer":              {"s: {zone_name: z1}", squashesPointer{&Zoned{"z1"}}},
		"the first of three tags":       {"s: {third: c, second: b, first: a}", threeTags{"a"}},
		"the second of three tags":      {"s: {third: c, second: b}", threeTags{"b"}},
		"a name claimed in capitals":    {"s: {host: H}", claimsInCapitals{Other: "H"}},
		"unexported, without tags":      {"s: {tier: t1}", embedsUntagged{untagged{"t1"}}},
		"inline, but with a name":       {"s: {where: {zone_name: z1}}", namedAndInline{Zoned{"z1"}}},
		"embedded pointer, unexported":  {"s: {tier_name: t1, port: 1}", embedsHiddenPointer{Port: 1}},
		"holds itself":                  {"s: {port: 1, child: {port: 2}}", Itself{Port: 1, Child: &Itself{Port: 2}}},
	} {
		got := reflect.New(reflect.TypeOf(tc.want))
		if err := storeWith(t, tc.src).View().UnmarshalKey("s", got.Interface()); err != nil {
			t.Errorf("%s: %v", name, err)
		}

		if !reflect.DeepEqual(got.Elem().Interface(), tc.want) {
			t.Errorf("%s: %+v, want %+v", name, got.Elem().Interface(), tc.want)
		}
	}
}

func TestUnmarshal_KeepsWhatATargetAlreadyHolds(t *testing.T) {
	t.Parallel()

	view := storeWith(t, "s: {zone_name: z1, any: {user_name: bob}}").View()

	target := struct {
		*Zoned
		Any  any
		Port int
	}{Zoned: &Zoned{"old"}, Any: &login{"old"}, Port: 80}

	if err := view.UnmarshalKey("s", &target); err != nil {
		t.Fatal(err)
	}

	if target.Zone != "z1" || target.Port != 80 || !reflect.DeepEqual(target.Any, &login{"bob"}) {
		t.Errorf("%+v, %+v, %d", target.Zoned, target.Any, target.Port)
	}
}

func TestUnmarshalSection_ExistsForEveryShapeThatDecodes(t *testing.T) {
	t.Parallel()

	view := storeWith(t, "zone_name: z1\ndbConfig: {user_name: bob}\nhost: H\n").View()

	if got, err := config.UnmarshalSection[inlinesNamed](view, ""); err != nil || !got.Exists || got.Value.Where.Zone != "z1" {
		t.Errorf("inlined by name: %+v, %v", got, err)
	}

	if got, err := config.UnmarshalSection[taggedName](view, ""); err != nil || got.Value.DB.User != "bob" {
		t.Errorf("a tag with capitals: %+v, %v", got, err)
	}

	if got, err := config.UnmarshalSection[Itself](view, "nowhere"); err != nil || got.Exists {
		t.Errorf("a type that holds itself: %+v, %v", got, err)
	}
}

func TestUnmarshal_NamesTheFieldThatFails(t *testing.T) {
	t.Parallel()

	var target struct {
		Server struct {
			Port int `mapstructure:"listen_port"`
		}
	}

	err := storeWith(t, "server: {listen_port: [1, 2]}").View().Unmarshal(&target)
	if err == nil || !strings.Contains(err.Error(), "listen_port") {
		t.Errorf("%v", err)
	}
}

func TestUnmarshal_AStructsOwnFieldComesBeforeASquashedOne(t *testing.T) {
	t.Parallel()

	var got ownFieldFirst
	if err := storeWith(t, "{title: mine, name: theirs}").View().Unmarshal(&got); err != nil || got.Name != "mine" {
		t.Errorf("%+v, %v", got, err)
	}
}

func TestUnmarshal_FillsWhatAPointerAlreadyHolds(t *testing.T) {
	t.Parallel()

	view := storeWith(t, "{zone_name: z1, tier_name: t1}").View()
	target := struct {
		*hidden
		Where any `mapstructure:",squash"`
	}{&hidden{"old"}, &Zoned{"old"}}

	if err := view.Unmarshal(&target); err != nil {
		t.Fatal(err)
	}

	if target.Tier != "t1" || !reflect.DeepEqual(target.Where, &Zoned{"z1"}) {
		t.Errorf("%+v, %+v", target.hidden, target.Where)
	}
}

func TestUnmarshal_SquashesNothingIntoAnEmptyInterface(t *testing.T) {
	t.Parallel()

	var target struct {
		Where any `mapstructure:",squash"`
	}
	if err := storeWith(t, "zone_name: z1").View().Unmarshal(&target); err != nil || target.Where != nil {
		t.Errorf("%+v, %v", target, err)
	}
}

type decodesItself struct{ held map[string]any }

func (d *decodesItself) UnmarshalMapstructure(value any) error {
	d.held, _ = value.(map[string]any)

	return nil
}

func TestUnmarshal_ATypeThatDecodesItselfIsGivenWhatWasWritten(t *testing.T) {
	t.Parallel()

	var got struct{ Own decodesItself }
	if err := storeWith(t, "own: {any_name: 1}").View().Unmarshal(&got); err != nil {
		t.Fatal(err)
	}

	if want := map[string]any{"any_name": 1}; !reflect.DeepEqual(got.Own.held, want) {
		t.Errorf("given %v, want %v", got.Own.held, want)
	}
}

// goSource holds its values as Go built them.
type goSource struct{ values map[string]any }

func (goSource) ID() string                        { return "go" }
func (goSource) Capabilities() config.Capabilities { return config.Capabilities{} }

func (g goSource) Load(context.Context, []config.Layer) ([]config.Layer, error) {
	return []config.Layer{{Source: config.Source{Name: "go"}, Values: g.values}}, nil
}

func TestUnmarshal_ReadsAStructFromATypedMap(t *testing.T) {
	t.Parallel()

	store, err := config.NewStore(t.Context(),
		config.WithBackend(goSource{map[string]any{
			"logins": []map[string]string{{"user_name": "bob"}},
			"ports":  []map[string]int{{"port": 80}},
		}}))
	if err != nil {
		t.Fatal(err)
	}

	var got struct {
		Logins []login
		Ports  []struct{ Port int }
	}
	if err := store.View().Unmarshal(&got); err != nil || !reflect.DeepEqual(got.Logins, []login{{"bob"}}) || got.Ports[0].Port != 80 {
		t.Errorf("%+v, %v", got, err)
	}
}

func TestUnmarshal_AKeyNoFieldReadsStaysOutOfTheStruct(t *testing.T) {
	t.Parallel()

	var got struct {
		Name  string `yaml:"title"`
		Label string `mapstructure:"lbl" yaml:"Name"`
	}

	view := storeWith(t, "{lbl: L, Name: N}", config.WithCaseSensitiveKeys()).View()
	if err := view.Unmarshal(&got); err != nil || got.Label != "L" || got.Name != "" {
		t.Errorf("%+v, %v; want only the label", got, err)
	}
}

func TestUnmarshal_PrefersTheKeySpelledLikeTheField(t *testing.T) {
	t.Parallel()

	spellings := []map[string]string{{"User_Name": "a", "user_name": "b", "USER_NAME": "c"}}

	store, err := config.NewStore(t.Context(), config.WithBackend(goSource{map[string]any{"logins": spellings}}))
	if err != nil {
		t.Fatal(err)
	}

	// Maps have no order, so one pass could be luck.
	for range 50 {
		var got struct{ Logins []login }
		if err := store.View().Unmarshal(&got); err != nil || got.Logins[0].User != "b" {
			t.Fatalf("%+v, %v", got, err)
		}
	}
}

// knowsOf is a Reader of the caller's own that answers for some keys only.
type knowsOf struct {
	config.Reader

	keys []string
}

func (knowsOf) SectionExists(string) bool { return false }

func (k knowsOf) IsSet(key string) bool { return slices.Contains(k.keys, key) }

func TestUnmarshalSection_ExistsWhereAReaderKnowsOnlyOneKey(t *testing.T) {
	t.Parallel()

	view := storeWith(t, "zone_name: z1").View()

	flat, err := config.UnmarshalSection[embedsEmbedding](knowsOf{view, []string{"zone_name"}}, "")
	if err != nil || !flat.Exists || flat.Value.Zone != "z1" {
		t.Errorf("an embedded struct's field: %+v, %v", flat, err)
	}

	for _, key := range []string{"dbConfig", "dbConfig.user_name"} {
		got, err := config.UnmarshalSection[taggedName](knowsOf{view, []string{key}}, "")
		if err != nil || !got.Exists {
			t.Errorf("%s: %+v, %v", key, got, err)
		}
	}
}
