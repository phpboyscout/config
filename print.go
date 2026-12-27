package config

import (
	"fmt"
	"io"
	"log/slog"
)

// Some types here hold their state through one named for them and ending in Ref.
// That puts it two pointers down, because fmt can't call a method on a value in
// an unexported field, and follows one pointer to print the fields instead.

// printText ignores the verb, width and flags. Without a Format method,
// fmt prints the fields.
func printText(st fmt.State, text string) { _, _ = io.WriteString(st, text) }

const nilText = "<nil>"

func counted(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}

	return fmt.Sprintf("%d %ss", n, noun)
}

func editText(path string, remove bool) string {
	if remove {
		return "remove " + path
	}

	return "set " + path
}

func (s *Store) text() string {
	if s == nil {
		return nilText
	}

	return "config store, " + counted(len(s.Snapshot().state().layers), "layer")
}

func (s *Snapshot) text() string {
	if s == nil {
		return nilText
	}

	return fmt.Sprintf("config snapshot, version %d, %s", s.Version(), counted(len(s.state().layers), "layer"))
}

func (v *View) text() string {
	switch {
	case v == nil:
		return nilText
	case v.prefix == "":
		return "config view"
	default:
		return "config view of " + v.prefix
	}
}

func (l Layer) text() string {
	n := 0
	for range l.Leaves() {
		n++
	}

	return l.Source.String() + ", " + counted(n, "key")
}

func (c Change) text() string { return editText(c.Path, c.Remove) }

func (e Edit) text() string { return editText(e.Path, e.Remove) }

func (s Section[T]) text() string {
	if s.Exists {
		return "config section, present"
	}

	return "config section, absent"
}

func (c SectionChange[T]) text() string {
	return fmt.Sprintf("config section change, version %d", c.Version)
}

func (s *ObservedSection[T]) text() string {
	if s == nil {
		return nilText
	}

	return fmt.Sprintf("observed config section, version %d", s.Version())
}

func pendingText(id string) string { return "write to " + id }

// Format prints what the Store is, and no configuration value.
func (s *Store) Format(st fmt.State, _ rune) { printText(st, s.text()) }

// LogValue logs the text Format prints.
func (s *Store) LogValue() slog.Value { return slog.StringValue(s.text()) }

// Format prints what the Snapshot is, and no configuration value.
func (s *Snapshot) Format(st fmt.State, _ rune) { printText(st, s.text()) }

// LogValue logs the text Format prints.
func (s *Snapshot) LogValue() slog.Value { return slog.StringValue(s.text()) }

// Format prints what the View is, and no configuration value.
func (v *View) Format(st fmt.State, _ rune) { printText(st, v.text()) }

// LogValue logs the text Format prints.
func (v *View) LogValue() slog.Value { return slog.StringValue(v.text()) }

// Format prints what the Layer is, and no configuration value.
func (l Layer) Format(st fmt.State, _ rune) { printText(st, l.text()) }

// LogValue logs the text Format prints.
func (l Layer) LogValue() slog.Value { return slog.StringValue(l.text()) }

// Format prints what the Change is, and no configuration value.
func (c Change) Format(st fmt.State, _ rune) { printText(st, c.text()) }

// LogValue logs the text Format prints.
func (c Change) LogValue() slog.Value { return slog.StringValue(c.text()) }

// Format prints what the Edit is, and no configuration value.
func (e Edit) Format(st fmt.State, _ rune) { printText(st, e.text()) }

// LogValue logs the text Format prints.
func (e Edit) LogValue() slog.Value { return slog.StringValue(e.text()) }

// Format prints what the Operation is, and no configuration value.
func (o Operation) Format(st fmt.State, _ rune) { printText(st, o.text()) }

// LogValue logs the text Format prints.
func (o Operation) LogValue() slog.Value { return slog.StringValue(o.text()) }

// Format prints what the Plan is, and no configuration value.
func (p Plan) Format(st fmt.State, _ rune) { printText(st, p.String()) }

// LogValue logs the text Format prints.
func (p Plan) LogValue() slog.Value { return slog.StringValue(p.String()) }

// Format prints what the NamedSource is, and no configuration value.
func (n NamedSource) Format(st fmt.State, _ rune) { printText(st, n.Name) }

// LogValue logs the text Format prints.
func (n NamedSource) LogValue() slog.Value { return slog.StringValue(n.Name) }

// Format prints what the Section is, and no configuration value.
func (s Section[T]) Format(st fmt.State, _ rune) { printText(st, s.text()) }

// LogValue logs the text Format prints.
func (s Section[T]) LogValue() slog.Value { return slog.StringValue(s.text()) }

// Format prints what the SectionChange is, and no configuration value.
func (c SectionChange[T]) Format(st fmt.State, _ rune) { printText(st, c.text()) }

// LogValue logs the text Format prints.
func (c SectionChange[T]) LogValue() slog.Value { return slog.StringValue(c.text()) }

// Format prints what the ObservedSection is, and no configuration value.
func (s *ObservedSection[T]) Format(st fmt.State, _ rune) { printText(st, s.text()) }

// LogValue logs the text Format prints.
func (s *ObservedSection[T]) LogValue() slog.Value { return slog.StringValue(s.text()) }

func (b *readerBackend) Format(st fmt.State, _ rune) { printText(st, b.ID()) }

func (b *readerBackend) LogValue() slog.Value { return slog.StringValue(b.ID()) }

func (b *codecBackend) Format(st fmt.State, _ rune) { printText(st, b.ID()) }

func (b *codecBackend) LogValue() slog.Value { return slog.StringValue(b.ID()) }

func (b *envBackend) Format(st fmt.State, _ rune) { printText(st, b.ID()) }

func (b *envBackend) LogValue() slog.Value { return slog.StringValue(b.ID()) }

func (f *filtered) Format(st fmt.State, _ rune) { printText(st, f.ID()) }

func (f *filtered) LogValue() slog.Value { return slog.StringValue(f.ID()) }

func (c *constrained) Format(st fmt.State, _ rune) { printText(st, c.ID()) }

func (c *constrained) LogValue() slog.Value { return slog.StringValue(c.ID()) }

func (n *nested) Format(st fmt.State, _ rune) { printText(st, n.ID()) }

func (n *nested) LogValue() slog.Value { return slog.StringValue(n.ID()) }

func (p *filePending) Format(st fmt.State, _ rune) { printText(st, pendingText(p.backend.ID())) }

func (p *filePending) LogValue() slog.Value { return slog.StringValue(pendingText(p.backend.ID())) }

func (p *filteredPending) Format(st fmt.State, _ rune) { printText(st, pendingText(p.filter.ID())) }

func (p *filteredPending) LogValue() slog.Value { return slog.StringValue(pendingText(p.filter.ID())) }

func (p *nestedPending) Format(st fmt.State, _ rune) { printText(st, pendingText(p.aggregate.ID())) }

func (p *nestedPending) LogValue() slog.Value { return slog.StringValue(pendingText(p.aggregate.ID())) }
