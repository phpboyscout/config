---
title: Write configuration
description: Persist a change to the layer that owns the key, with comments and structure intact.
tags: [how-to, writes]
---

# Write configuration

You need to persist a change: a user flipped a setting, a command took a `--set` flag, a
first-run wizard is writing its answers. This guide covers planning a write, applying it,
where the change lands, and what to do when it does not go through.

Everything here goes through the `Store`. It is the only component that writes, which is
what lets a write be routed to the correct layer, validated, and reflected in the next
snapshot without a round trip through the filesystem.

## Setup

Every snippet below assumes a `store` and a `ctx`. If you do not already have one, this is
the whole of it:

```go
import (
	"context"

	"gitlab.com/phpboyscout/go/config"
)
```

```go
ctx := context.Background()

store, err := config.NewStore(ctx,
	config.WithFiles(config.OS(), "/etc/app/base.yaml", "/etc/app/prod.yaml"),
	config.WithEnv("APP"),
)
if err != nil {
	return err
}
```

The two files are why routing has something to choose between, and the environment layer
is why a write can succeed without taking effect. Both come up below. See
[Load & merge](load-and-merge.md) for the full set of source options.

## Plan first: a dry run that cannot drift

`Plan` routes changes without writing anything:

```go
plan, err := store.Plan(
    config.Set("server.port", 9090),
    config.Set("server.name", "prod-eu-1"), // a key no layer defines yet
    config.Remove("server.tls.cert"),
)
if err != nil {
    return err
}

fmt.Print(plan)
// set server.port → /etc/app/prod.yaml
// set server.name → /etc/app/prod.yaml (new key)
// remove server.tls.cert → /etc/app/prod.yaml
```

A line carries `(new key)` when the change creates a key rather than replacing one, and
`— shadowed by <source>` when the write will land but not take effect.

`Plan.String()` renders the plan for a `--dry-run` flag or a preview pane. The routing it
shows is not an approximation of what `Apply` would do. It is the same routing pass,
which is why a dry run here cannot drift from the real thing the way a separate preview
implementation would.

For anything more than printing, walk the operations:

```go
for _, op := range plan.Operations {
    fmt.Println(op.Change.Path, "→", op.Target)

    if op.Creates {
        fmt.Println("  this key is new to that layer")
    }

    if !op.Effective() {
        fmt.Println("  will be shadowed by", op.ShadowedBy)
    }
}
```

`plan.Targets()` gives the distinct layers a plan will touch, and `plan.Effective()`
reports whether every operation will be visible once written.

Producing a plan is the expensive part of an apply; executing it is not. Planning before
applying costs you very little.

## Apply

```go
snap, err := store.Apply(ctx,
    config.Set("server.port", 9090),
    config.Remove("server.tls.cert"),
)
if err != nil {
    return err
}

fmt.Println(config.NewView(snap).GetInt("server.port")) // 9090
```

`Apply` takes a batch. Pass every change you want to land together in one call: routing
runs once, each affected document is parsed once, and each target file is written once. A
settings screen saving fifty fields should make one `Apply` call, not fifty.

The snapshot you get back is built **from the content just written**, not by re-reading
the files afterwards. There is no window in which the configuration in memory disagrees
with the configuration on disk, and no waiting on a watcher to notice. Observers are
notified exactly once for the whole batch, and not at all if the write left the
resolved configuration exactly as it was. The file may still have been rewritten, but
observers react to values, and none of them moved.

`Set` and `Remove` are one type, `Change`, rather than two methods, because they route
identically and often need to land together. Replacing a subtree by removing some keys and
setting others only works if both halves commit as one batch.

## Knowing exactly what was written

If your tool keeps a hash of a file, for example to notice that somebody else has edited
it, don't read the file again after a write to get the new one. An edit made in that
instant would be hashed as if it were yours. `ApplyWithReport` writes exactly as `Apply`
does, and also returns the SHA-256 of each file before and after:

```go
report, err := store.ApplyWithReport(ctx, config.Set("server.port", 9090))
if err != nil {
    return err
}

for _, f := range report.Files {
    if trusted[f.Path] == f.Before {
        trusted[f.Path] = f.After
    }
}
```

Check `Before` as the example does. It is the hash of the content your change was made
to, so if it isn't the one you recorded, the new file contains an edit you haven't seen.

`report.Snapshot` is what `Apply` would have returned. `Path` is the file as you gave it to
the store, so a symbolic link keeps its own name. A file that didn't exist has the hash of
no bytes as its `Before`. Only whole files are reported, so a write to a key-value source
such as Consul, or to `config-filekv`, has no entry. If the write fails there is no report.

Don't log these hashes. A small file's content can be recovered from its hash by guessing.

## Where a change lands

Routing walks the layers in **reverse merge order** and takes the **first writable
match**:

- a key some writable layer already defines routes to the **highest-precedence writable
  layer that defines it**;
- a key nothing defines routes to the **highest-precedence writable layer**, full stop.

The reason is visibility. Write to the layer that already wins and the value you set is
the value you read back. Write to the base instead and your edit is immediately shadowed
by the overlay above it, which looks to the user exactly like the write silently failed.

**Environment variables and flags are never write targets.** They are readable layers like
any other, but they have nowhere to persist to, so routing skips them. The same is true of
a layer added at runtime with `AddLayer`. If everything that could hold a change is
read-only, `Apply` returns `ErrNoWritableLayer` rather than picking something arbitrary.

## Naming the layer yourself

You can override routing by pinning a change to a layer:

```go
plan, err := store.Plan(
    config.Set("server.port", 9090, config.To("/etc/app/base.yaml")))
```

!!! warning "Reach for this sparingly"

    Routing's default is right far more often than a hand-picked target, and pinning is
    how an edit ends up written somewhere nobody reads. `Plan` will tell you where a
    change is going and whether anything still outranks it, so check it before you commit
    to a pin.

**The case that genuinely justifies it is promotion**: moving a setting from a
project-scoped config up into a user's global one, where the two are layers of the same
store. The value has to land in a specific layer, and that layer is not the one routing
would pick. That is the whole point of the operation.

```go
// promote, and clear the project's own copy so the promoted value is not
// immediately shadowed by it
store.Apply(ctx,
    config.Set("theme", "dark", config.To("~/.myapp/config.yaml")),
    config.Remove("theme"),
)
```

`To` and `ToDocument` work on `Remove` as well as `Set`, and inside a batch. That is what
makes the pair above one atomic-as-the-backend-allows operation rather than two writes
with a window between them.

### What a name matches

`WritableTargets()` lists exactly the layers `To` will accept, in precedence order:

```go
for _, target := range store.WritableTargets() {
    fmt.Println(target)
}
```

- **Only `Name` and `Document` are matched.** That is why `To` takes a name rather than
  a `config.Source`: a `Source` built by hand invites filling in `Kind` or `Writable`
  and believing they select something.
- **A multi-document file** shares one name across its documents, so `To(name)` means
  document 0. Use `ToDocument(name, 1)` to address the second.
- **A name matching nothing returns `ErrInvalidTarget`**, rather than falling back to
  routing. A typo is a typo, not a request to guess.
- **Where more than one layer carries a name**, the highest-precedence one wins, being
  the one whose value you can read back.
- **A key a backend does not contribute is not a target.** That includes keys hidden by
  [a filter](filter-a-backend.md), which is how a filtered backend stops being written
  to without being made read-only.

Pinning does **not** opt you out of the sensitive-key guard. A write of a key a
sensitive source defines is still refused if the target is not itself sensitive, pinned
or not; that is a safety invariant rather than a routing preference. See
[`ErrSensitiveLeak`](#errors-worth-branching-on).

## "Written, but it still does not take effect"

A write can succeed and change nothing about the resolved configuration, because a
higher-precedence layer still defines the key. This is not an error, since writing the file is
what you asked for, but a caller who cannot say so will leave the user staring at a
setting that refuses to move.

`Operation.Effective()` reports whether the change will be visible once written, and
`Operation.ShadowedBy` names the layers still winning, lowest first:

```go
plan, err := store.Plan(config.Set("db.host", "prod-db"))
if err != nil {
    return err
}

for _, op := range plan.Operations {
    if !op.Effective() {
        winner := op.ShadowedBy[len(op.ShadowedBy)-1]

        fmt.Printf("%s will be written to %s but %s still wins\n",
            op.Change.Path, op.Target, winner)
    }
}
// db.host will be written to /etc/app/prod.yaml but env:APP_DB_HOST still wins
```

Surface this. The commonest cause is an environment variable set in a shell or a container
spec, and it is invisible to anyone reading the config file.

## Creating a file that does not exist yet

A configured file that is not on disk is still a routing candidate. That matters: on a
fresh install the highest-precedence writable layer is usually a user overlay nobody has
created yet, and leaving it out would make routing depend on whether a file happened to
exist.

```go
store, err := config.NewStore(ctx,
    config.WithFiles(config.OS(), "/etc/app/base.yaml", "/home/u/.app.yaml"))
if err != nil {
    return err
}

_, err = store.Apply(ctx, config.Set("server.port", 9090))
```

If `~/.app.yaml` does not exist, `Apply` creates it, containing an ordinary block-style
document with the intermediate keys synthesised:

```yaml
server:
  port: 9090
```

Only a `Set` creates a file. Removing a key from one that isn't there does nothing.

## Comments survive

Writing does not serialise the merged view over the top of your file. Each target document
is edited in place, so **comments stay attached to the keys they describe**, and key
order, quoting, block scalars, anchors, aliases and merge keys are preserved. Repeated
writes converge rather than drifting.

Every byte outside the edit comes back exactly, blank lines, indentation and comment
alignment included. Two things are worth knowing before they surprise you:

- **Some documents are refused at load**, with `ErrBackendUnsafe`, because they cannot be
  edited safely: an alias with no anchor, or a mapping with two keys that are the same
  value. Fix the file.
- **Invisible characters are escaped in what you write.** Everything a reader can see
  survives verbatim; bidirectional controls and zero-width characters in a value you set
  become escapes, because they make a document render one way and parse another. A value
  already in the file is left as it is.

The full contract, and the reasoning behind both, is in
[what survives a write](../explanation/write-fidelity.md).

## Setting a map replaces the whole subtree

A map-valued `Set` **replaces** the node it addresses. Keys absent from your map are
removed:

```go
_, err := store.Apply(ctx, config.Set("avatars.default", map[string]any{
    "url":  "https://example.invalid/a.png",
    "size": 64,
}))
```

Anything previously under `avatars.default` and not in that map is gone. This is
deliberate: deep-merging would make "this subtree is now exactly this" inexpressible, and
that is precisely what a consumer replacing a catalogue needs.

**It is a sharp edge.** By supplying a map you assert ownership of that subtree and accept
that comments, anchors and block styles *within* it may not survive; see
[why replacing a map is different](../explanation/write-fidelity.md#why-replacing-a-map-is-different).

If you know what changed, say so precisely. Diff your before and after, and issue targeted
`Set` and `Remove` calls for the differences. `Remove` is what makes that possible, and it
is the reason whole-subtree replacement existed at all.

Finally, an empty map is a value, not a delete. `Set("section", map[string]any{})` sets the
subtree to `{}`; `Remove` is the only way to remove a key. By the same rule, removing the
last key of a mapping leaves `section: {}` behind rather than deleting the parent, and
removing the last element of a sequence leaves `[]`.

## Conflicts

Execution is prepare → verify → commit. Everything expensive or likely to fail happens
while nothing is visible; the commit itself is a sequence of atomic renames.

The verify step re-checks every target against a fingerprint of what was read. If anything
changed underneath (another process, a text editor, a deploy tool), the whole batch is
abandoned with `ErrConflict` and **no target is modified**. Committing over it would
silently discard someone else's work.

The recovery is to reload and try again, ideally after telling the user what happened:

```go
_, err := store.Apply(ctx, changes...)
if errors.Is(err, config.ErrConflict) {
    if err := store.Reload(ctx); err != nil {
        return err
    }

    // Re-plan against the new state: routing may now choose differently, and a
    // shadowed-write report computed against the old state is stale.
    _, err = store.Apply(ctx, changes...)
}
```

Do not loop on this blindly. If two processes are both writing the same file, retrying
just means the last one wins more slowly. Where the conflict represents a genuine
disagreement, put it in front of a person.

Be clear about the limit: **serialisation is in-process only**. Concurrent `Apply` calls
within one process cannot interleave, so two writers can never both decide to write and
then overwrite each other. Across processes there is no lock, because portable cross-process
locking needs lock files and is out of scope, so conflict detection is the whole defence.
It is a good defence, but it is detection, not prevention.

## Validation

If the Store carries a schema, a write is validated against the candidate snapshot it
would produce, and the same construction path a reload uses builds that snapshot. Only
violations your change introduces are rejected; a configuration that is already invalid
stays editable. A rejected write modifies nothing, and the failure wraps
`ErrInvalidConfig`. The full behaviour, with the error text, is in
[Validate configuration](validate-config.md#writes-are-validated-too-but-only-for-what-they-break).

## Never write from inside an observer

`Apply`, `Reload` and `AddLayer` return `ErrWriteFromObserver` when called from within
an observer callback. Each such write is itself a change, which notifies, which runs the
observer again, so it is refused outright. See
[hot-reload](hot-reload.md#do-not-write-from-inside-an-observer) for why.

If an observer needs to change configuration, take the write *out* of the observation:

```go
store.AddObserverFunc(func(cfg config.Observed) error {
    // derive is your own function: whatever turns a region into the value
    // this process needs written back.
    want := derive(cfg.GetString("region"))

    select {
    case pending <- want: // hand it to a worker and return
    default:
    }

    return nil
})
```

The worker goroutine then calls `Apply` normally. Serialising and de-duplicating those
deferred writes is yours to decide, because you are the only one who knows which of them
still matter.

The check is scoped to the goroutine running the callback, so an unrelated goroutine
writing while observers happen to be executing is not refused.

## Errors worth branching on

Match with `errors.Is`.

| Error | Meaning |
|---|---|
| `ErrConflict` | a target changed since it was read; nothing was written |
| `ErrNoWritableLayer` | every layer that could hold the change is read-only |
| `ErrNotWritable` | a change was routed at a backend that cannot persist |
| `ErrNoChanges` | `Apply` or `Plan` was called with nothing to do |
| `ErrInvalidPath` | the dotted path is malformed |
| `ErrInvalidTarget` | a pinned target names no writable layer, or a new file was pinned to a document other than the first |
| `ErrInvalidConfig` | the change would make the resolved configuration invalid |
| `ErrBackendUnsafe` | a source contains a construct that cannot be safely round-tripped |
| `ErrWriteFromObserver` | a write was attempted from inside an observer callback |
| `ErrSensitiveLeak` | the change would write a sensitive source's key into a non-sensitive layer |
| `ErrPartialCommit` | a multi-target commit failed partway and could not be fully rolled back |

`ErrPartialCommit` is the one that should never happen and must not be glossed over.
Targets commit one after another. If one fails, the Store restores those already
committed; if restoration also fails, the error names precisely which targets are in which
state. A caller is never
left guessing, and neither should the user be.

## Related

- [What survives a write](../explanation/write-fidelity.md): the fidelity contract in full
- [Provenance](../explanation/provenance.md): who supplied a value and what shadows it
- [The Store](../explanation/the-store.md): why one component owns config I/O
- [Hot-reload](hot-reload.md): reacting to changes made outside this process
- [Errors](../reference/errors.md): every error value a write can return, and what to do about each
- [Defaults and limits](../reference/defaults-and-limits.md#file-modes-and-write-staging): the modes a created file and directory carry
