---
title: Bound what a backend contributes
description: Use allow and deny lists to narrow a backend's key space, without narrowing the backend itself.
tags: [how-to, backends, filtering, secrets]
---

# Bound what a backend contributes

A backend contributes everything it can see. That is right for a config file you own,
and wrong when the credential is broader than the application: a Consul prefix or an SSM
path the token can read entirely, where this service should only read its own subtree.

`config.Filtered` wraps any backend and bounds its key space:

```go
config.NewStore(ctx,
    config.WithFiles(fsys, "config.yaml"),
    config.WithBackend(config.Filtered(vault,
        config.Allow("db.**", "cache.**"),
        config.Deny("db.password"))),
)
```

It is a decorator over the `Backend` interface, so the same rules apply to a secrets
manager, a parameter store, a file, or a nested store. There is nothing per-backend to
learn.

## What the patterns mean

Patterns match the **dotted path a key resolves at**, not the backend's native
addressing, so you do not need to know whether a store nests by `/`, by underscore, or not
at all.

| Pattern | Matches | Does not match |
|---|---|---|
| `db.host` | `db.host` | `db`, `db.host.name` |
| `db.*` | `db.host` | `db.primary.host`, `db` |
| `db.**` | `db.host`, `db.primary.host` | `db`, `cache.host` |
| `**` | everything | nothing |

In a store that folds keys, a pattern matches every spelling of its key: `Deny("db.password")`
hides `DB.Password` and `db.password` alike. In a store built with `WithCaseSensitiveKeys`, a
pattern matches only the spelling it is written in.

The segment boundary is the whole design. `*` stops at one; `**` crosses any number.
Patterns are deliberately not regular expressions. A regexp invites patterns that cross
boundaries in ways that are hard to reason about against a tree, and a mistake in one
silently **widens** a filter rather than narrowing it, the wrong direction when what it is
holding back is a secret.

## Allow, deny, and which wins

- **Neither**: everything passes.
- **`Allow` only**: a whitelist.
- **`Deny` only**: a blacklist.
- **Both**: allow, then deny. **Deny wins.**

Deny winning is the safe reading: a caller who has written both has expressed a
narrowing intention twice, and resolving the overlap the other way would let an `Allow`
re-expose something explicitly denied.

## A denied key is invisible, not an error

The layer simply does not carry it. Reads fall through to whatever lower layer defines
it, and if nothing does, the key is absent exactly as though the backend never held it.

Writes follow the same rule: routing passes over a backend that denies the key, so the
write lands in the next writable layer. That is what *"this backend does not own this
key"* should mean. Three cases follow from it:

- With no other writable layer, the write fails with `ErrNoWritableLayer`.
- Pinning a denied key to the filtered backend with `config.To` fails with
  `ErrInvalidTarget`.
- A section counts as denied if any key inside it is. Set the permitted keys one by one
  to write them here. On a secret store, a section that mixes the two
  [can be refused](#saving-to-a-filtered-secret-store).

`Remove` works on anything the filtered backend shows you, except a
[section with hidden keys](#a-section-with-hidden-keys-cant-be-replaced-or-removed-whole). If a denied
key should be refused and reported instead, use [`Constrained`](compose-schemas.md#bound-what-a-source-may-contribute).

!!! warning "This is a visibility bound, not a security control"

    Filtering happens **after** the backend has fetched and parsed. A denied key is
    still read from the remote system, still crosses the network, and still sits in
    memory briefly.

    If your goal is that the process never receives a value, narrow the **credential**
    or the backend's own configuration. `Filtered` bounds what your configuration
    *exposes*, not what your client *fetches*.

## Filtering a secrets backend

A denied key on a `Sensitive` backend keeps its sensitive marking even though it is
hidden. So this still fails:

```go
store.Apply(ctx, config.Set("db.password", "new"))
// → ErrSensitiveLeak
```

That asymmetry is deliberate, and it is the one place `Filtered` behaves differently
depending on what it wraps.

The leak guard works by asking which source *defines* a key. A filtered-out key defines
nothing, so without this marking, denying `db.password` on Vault would make a write of it
route into the plain file beneath and **not** be refused. The filter would have quietly
re-opened the hole [`ErrSensitiveLeak`](../explanation/backends.md) exists to close, and
the failure would be a secret on disk with no error at all.

Two consequences worth knowing:

- **A denied secret becomes unwritable anywhere**, rather than routing down. That is the
  intended outcome: *"do not expose this secret"* should not mean *"so write it
  somewhere worse"*.
- **Only paths the backend actually holds are guarded.** The withheld set is recorded
  from real data rather than derived from the rules, so denying a key the backend does
  not have refuses nothing. A map is judged by the leaves it carries, so
  setting a whole section is refused when the section includes a hidden secret.

## Saving to a filtered secret store

This applies to a secret store you can write to, such as [the OS keychain](keychain.md). A read-only
one, such as Vault, takes no writes: a key it holds is refused, and any other goes to the file.

A write that mixes permitted and denied keys is refused, if passing over the secret store would take
it to a plain file. With `Allow("db.password")`, this fails even while the store is empty:

```go
store.Apply(ctx, config.Set("db", map[string]any{"password": "new", "user": "app"}))
// → ErrSensitiveLeak, naming db.password
```

A map written at a permitted key that the pattern doesn't reach inside, such as a map at
`db.password` here, is refused the same way.

A key beneath a permitted one isn't permitted by it, so with the same filter, setting
`db.password.value` goes to the file. To cover what is beneath a key as well as the key, allow both:
`Allow("db.password", "db.password.**")`.

!!! warning "A section the file already holds is saved to the file"

    If the file already has a `db` section and the secret store holds nothing in it, the whole
    write above goes to the file, the password included, as it does without a filter.

So save a secret key by itself, pinned to the secret store by its ID:

```go
store.Apply(ctx, config.Set("db.password", "new", config.To(keychain.ID())))
```

The pin matters when the file holds `db.password` too, because an existing key is otherwise saved
where it already is. The pinned write leaves that old copy in the file, so remove it yourself.

A write you pin to the file isn't passing over anything, so it isn't refused for holding a permitted key.

## A section with hidden keys can't be replaced or removed whole

Setting `db` to a new map, or removing `db`, would also delete the `db.password` a filter
is hiding, and you would never see it go. `Apply` returns `ErrInvalidTarget` and writes
nothing. The error names the section and not the keys hidden in it.

Set or remove the visible keys one by one instead:

```go
store.Apply(ctx, config.Set("db", map[string]any{"host": "x"})) // ErrInvalidTarget
store.Apply(ctx, config.Set("db.host", "x"))                    // fine; db.password stays
```

## Capabilities pass through

A filtered writable backend is still writable; a filtered watchable one still watchable.
The wrapper claims exactly what the backend underneath it claims. Claiming more would let
the store take a path the backend cannot honour; claiming less would silently drop a
capability you configured.

`ID()` and `Capabilities()` forward unchanged, which matters more than it looks:

- The write path finds a backend by matching a layer's `Source.Name` against `ID()`, so
  a decorator that renamed itself would contribute layers no write could ever reach.
- The store reads `Capabilities().Sensitive` directly, so a decorator returning empty
  capabilities would strip the flag from a secrets backend entirely.

Both are asserted by tests that fail if the forwarding is removed.

If you wrap a filtered backend in a decorator of your own, forward
[`KeyCaseBinder`](https://pkg.go.dev/gitlab.com/phpboyscout/go/config#KeyCaseBinder) to it.
Otherwise the filter never learns the store's key mode, and in a case-sensitive store it
goes on matching patterns in any case.

## Related

- [Backends and capabilities](../explanation/backends.md): what a backend declares, and what the store does with it
- [Write configuration](write-config.md): where a write lands, and how to name a layer yourself
- [Keep tokens in the OS keychain](keychain.md): a sensitive backend worth bounding
- [Keys and paths](../reference/keys-and-paths.md#filter-patterns-for-allow-and-deny): the exact pattern grammar, with worked matches
- [Errors](../reference/errors.md#errsensitiveleak): why a filtered secret still cannot be written to a plain layer
