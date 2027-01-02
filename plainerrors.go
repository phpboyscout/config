package config

import (
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/go-viper/mapstructure/v2"

	"gitlab.com/phpboyscout/go/errors"
)

// reworded says what went wrong in our own words. Its cause can be matched, but
// it has no Unwrap, because a logger that prints the whole chain would show it.
type reworded struct {
	text  string
	cause error
}

func (r *reworded) Error() string        { return r.text }
func (r *reworded) Is(target error) bool { return errors.Is(r.cause, target) }
func (r *reworded) As(target any) bool   { return errors.As(r.cause, target) }

// yamlWording replaces the YAML library's messages that quote the document.
//
//nolint:gochecknoglobals // a fixed table
var yamlWording = []struct {
	theirs *regexp.Regexp
	ours   string
}{
	{regexp.MustCompile("(?s)cannot construct !!\\w+ `.*` into map.*"), "the document is a single value, not a set of keys"},
	{regexp.MustCompile("(?s)cannot construct !!\\w+ `.*` as a (!!\\w+)"), "a value isn't the $1 its tag says"},
	{regexp.MustCompile("(?s)unknown anchor '.*' referenced"), "an alias names an anchor that isn't defined. Quote a value that starts with *"},
	{regexp.MustCompile("(?s) ?`.*`"), ""},
}

// yamlProblem says what is wrong with a document without quoting from it.
func yamlProblem(err error) error {
	text := strings.Replace(strings.TrimPrefix(err.Error(), "yaml: "), "construct errors: ", "", 1)

	for _, w := range yamlWording {
		text = w.theirs.ReplaceAllString(text, w.ours)
	}

	return &reworded{text: text, cause: err}
}

// plainErrors runs hook and says what a failure is in our own words when reword
// asks for it. What a hook says about text can quote it.
func plainErrors(hook mapstructure.DecodeHookFunc, reword func(err error, from reflect.Value) bool) mapstructure.DecodeHookFuncValue {
	return func(from, to reflect.Value) (any, error) {
		out, err := mapstructure.DecodeHookExec(hook, from, to)
		if err == nil || !reword(err, from) {
			return out, err
		}

		text := "isn't a valid " + to.Type().String()
		if to.Type() == reflect.TypeFor[time.Time]() {
			text += ", such as 2006-01-02T15:04:05Z"
		}

		return nil, &reworded{text: text, cause: err}
	}
}

func always(error, reflect.Value) bool { return true }

func quotes(err error, from reflect.Value) bool {
	text := strconv.Quote(from.String())

	return strings.Contains(err.Error(), from.String()) || strings.Contains(err.Error(), text[1:len(text)-1])
}
