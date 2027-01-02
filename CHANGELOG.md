# Changelog

## [v0.26.0](https://gitlab.com/phpboyscout/go/config/-/releases/v0.26.0)

[Compare to previous version](https://gitlab.com/phpboyscout/go/config/-/compare/v0.25.1...v0.26.0)

### Notes

- Some decoding errors are worded differently. A YAML document that is a single value, a value that doesn't match its tag, and an alias with no anchor are each described in plain words with the document and, where it's known, the line. A file with either of the last two was already refused before that point, and its wording hasn't changed. Text that can't be read as a type such as `time.Time`, `time.Duration` or `netip.Addr` is reported as "isn't a valid" one. A type of your own with an `UnmarshalText` method usually keeps its own message. `errors.Is` and `errors.As` still match what they matched before. `errors.Unwrap` no longer reaches the underlying library's error.

- An `Apply` across several files now writes every new file beside its target before it replaces the first. If one directory can't be written, or the disk is full, you get a plain error and no config file has changed, where you used to get `ErrPartialCommit` or a write that had to be undone. A write that does have to be undone can now restore a read-only file, and can't leave one half written.

- If you cancel an `Apply` that writes to several sources, the ones already written are now put back, remote ones included. Before, they kept the new values and you got `ErrPartialCommit`. `Apply` can take up to 20 seconds per source to return after you cancel it.

- When a change seen by `Watch` can't be loaded because a source is briefly out of reach, the store now tries again until it can, after one second at first and at most a minute apart. It used to keep the old values until the next change. While it retries, `OnReloadError` is called again only when the error's text changes. A source that doesn't parse, fails validation or spells one key two ways isn't retried, and `Reload` still tries once.

- Decoding into a struct now follows its tags in five cases where it silently didn't: a `mapstructure` name with capitals whose struct has `yaml` or `json` tags inside, an embedded struct with such tags inside, a named field marked `,inline`, a field whose name is another field's tag, and an embedded struct that a tag names. The last two can change what your program reads. `Host` tagged `yaml:"name"` beside `Name` tagged `yaml:"host"` now reads each value where its tag says, where before they were swapped. An embedded struct tagged `yaml:"common"` now reads the `common` section, where before it read its parent's keys. An embedded pointer to a struct is now filled from its parent's keys, as an embedded struct is. `UnmarshalSection` no longer hangs on a struct that holds a pointer to its own type.

- You can now set and remove a YAML key that is a number or a boolean, such as `8080:` or `true:`. In a mapping that uses a merge key (`<<: *base`), setting part of an inherited section, or removing something inherited, now fails with `ErrInvalidTarget`. Before, setting one key made the rest of the section disappear, and the removal did nothing. Set the section as a whole, or change it where it's defined. You can still override a single inherited value.

- Writing to a nested store through an outer one, with `NestedPromotable` and `To`, now also has to satisfy the nested store's own schema and constraints. A write it would refuse directly fails with `ErrInvalidConfig`, naming the nested store, and changes nothing. Before, the write went through and the nested store could then fail to load. Pick a value the nested store allows, or keep it in the outer store.

- A schema built from struct tags now checks the fields inside an untagged pointer to a struct, such as `Server *ServerConfig`, exactly as it does for the struct itself. They were ignored before. Configuration that used to load can now be refused, and the error names the key. If the whole section is optional, drop `validate:"required"` from the keys inside it.

- `Store.Validate` now reports what the `WithSchema` schema and constraints on the environment or a nested store object to. Before, it could call a configuration valid that the load had just rejected. A command that checks configuration this way may start to report problems that were already there. When you pass a path, constraint failures outside it are no longer listed.

### Features

- read each struct field where its tags say ([ecb28e7](https://gitlab.com/phpboyscout/go/config/-/commit/ecb28e79a498a7d53d601b7cd40003285256436a))
- edit YAML keys as they load, and don't hide inherited ones ([d51f3ef](https://gitlab.com/phpboyscout/go/config/-/commit/d51f3ef53705a6f2e8a4bd6026c1e5a31715ba5f))
- hold a promotion to the nested store's own schema ([e01b022](https://gitlab.com/phpboyscout/go/config/-/commit/e01b022bf173c75139cf1c3856847fd38fa44091))
- check a pointer to a struct as the section it is ([87abed7](https://gitlab.com/phpboyscout/go/config/-/commit/87abed76977c5c75b06b6f24cdc647adfde94e73))

### Bug Fixes

- say what is wrong with a value or document in our own words ([bba71e7](https://gitlab.com/phpboyscout/go/config/-/commit/bba71e716963b5ecfa7c716c7408d893c2431458))
- stage every file before replacing the first ([44e1303](https://gitlab.com/phpboyscout/go/config/-/commit/44e13031371f90c12c5dc459f83309fea49b7151))
- undo a half-finished write after the caller cancels ([f21a6ee](https://gitlab.com/phpboyscout/go/config/-/commit/f21a6eef719b21def816a7b40b095b119c0fe37e))
- try a failed watch reload again until it succeeds ([1f0f273](https://gitlab.com/phpboyscout/go/config/-/commit/1f0f2735be81618f547a5b21187fe1bfd0678043))
- make Store.Validate ask everything the load asked ([e31411e](https://gitlab.com/phpboyscout/go/config/-/commit/e31411e89a3dc79d12238c3101dacafbb62cd3c6))

## [v0.25.1](https://gitlab.com/phpboyscout/go/config/-/releases/v0.25.1)

[Compare to previous version](https://gitlab.com/phpboyscout/go/config/-/compare/v0.25.0...v0.25.1)

### Notes

- A string such as `2022-06-28`, `1_000` or `0b11` is now written in quotes and reads back as the string you gave, in lists, maps and keys too. Before, it was written plain and read back as a date or a number, with no error. A value already in a file stays as it is until you set it again.

- A config file that is a relative link inside a linked directory, a common dotfiles layout, is now written where the system finds it. Before, `Apply` could overwrite an unrelated file, or create a stray one, and report success.

- A value promoted into a `Nested` store stays published. Before, the outer store's next write put the old value back in memory and told observers so, though the file was right. The nested store's own values are now current as soon as `Apply` returns, but its observers still wait for its next reload.

- Setting or removing a whole section of a `Filtered` source now fails with `ErrInvalidTarget` when the filter hides keys under it, where it used to delete them. The error names the section only. Set or remove the visible keys one by one instead.

### Bug Fixes

- **yaml**: quote a string the value parser would read as something else ([df34396](https://gitlab.com/phpboyscout/go/config/-/commit/df343967f2ac905ecc19d081671e5baf9541848c))
- **write**: follow links through linked directories ([902afb4](https://gitlab.com/phpboyscout/go/config/-/commit/902afb445adf4f0f68f1db85f202e2a63cd70933))
- **store**: keep a promoted value published ([30e64c4](https://gitlab.com/phpboyscout/go/config/-/commit/30e64c4cec78de16ee661be6cdc68bc39aac9485))
- **store**: refuse a section write that would delete hidden keys ([a3b4d82](https://gitlab.com/phpboyscout/go/config/-/commit/a3b4d8218a651fb632e9363d84e95248947360d0))

## [v0.25.0](https://gitlab.com/phpboyscout/go/config/-/releases/v0.25.0)

[Compare to previous version](https://gitlab.com/phpboyscout/go/config/-/compare/v0.24.2...v0.25.0)

### Notes

- The backendconformance suite has a new case, prints_no_values. It prints and logs a backend and its pending writes, and fails if a value it gave them shows. The guide to writing a custom backend shows how to keep values out.

- A Store, View, Plan, Layer, Change and the types around them now print and log as a short description, such as "config.yaml, 12 keys", and not as the values they hold. The package documentation lists the cases where a value can still print, such as a Layer in an unexported field of your own struct. The text is for people and may change, so don't parse it. JSON is unchanged: a Layer, Change, Plan or other type with exported fields still holds its values there, and a Store or View writes {}. A JSON log writes the short description when one of these types is logged on its own, and that JSON when it sits inside another value. A copy of a Store or an ObservedSection now shares its state with the original.

### Features

- **backendconformance**: check that a backend prints no values ([178249f](https://gitlab.com/phpboyscout/go/config/-/commit/178249f0fa9f3912adad6821d3b9f8eac855a4fd))
- print what a config type is, never what it holds ([4b870a4](https://gitlab.com/phpboyscout/go/config/-/commit/4b870a4ebbc813601abadf513730dfc4b2b183a7))

## [v0.24.2](https://gitlab.com/phpboyscout/go/config/-/releases/v0.24.2)

[Compare to previous version](https://gitlab.com/phpboyscout/go/config/-/compare/v0.24.1...v0.24.2)

### Notes

- A write that would pass over a filtered, writable secret source into a plain file is refused with `ErrSensitiveLeak` if it holds a key the filter permits, or is a map at such a key. The error names the key. Save a section's permitted and denied keys separately, and each goes where it belongs. A section the plain file already holds is still saved there whole, secret keys included, if the secret source holds nothing in it: save a secret key by itself, pinned to its source with `config.To`.

### Bug Fixes

- **deps**: update module gitlab.com/phpboyscout/go/yamldoc to v0.10.3 ([a8a7f75](https://gitlab.com/phpboyscout/go/config/-/commit/a8a7f7578a4cc232e9ed4d277e7a88f1c1763e05))
- **store**: keep a filtered secret source's own keys out of plain layers ([7707a97](https://gitlab.com/phpboyscout/go/config/-/commit/7707a9725bbbb7991d024f04f1fdda36d3fbc282))

## [v0.24.1](https://gitlab.com/phpboyscout/go/config/-/releases/v0.24.1)

[Compare to previous version](https://gitlab.com/phpboyscout/go/config/-/compare/v0.24.0...v0.24.1)

### Notes

- A watched file that is removed or renamed and then written again is noticed, as documented. Before, watching that file ended for good and nothing was reported. A native watch whose event queue overflows also carries on by polling, and reloads at once in case it missed a change.

- `ErrPartialCommit` now says what state every source in the write is in, with the keys that were going to it: failed, written and not put back, put back, or never written. That includes each source of a nested store, whose own partial commit used to come back as an ordinary error. When a nested store's write fails and is fully undone, the error now lists its sources too, so its text has changed. It also wraps every rollback error, where it used to keep only the first. A running store can't repair a file that somebody else has made invalid: correct the file directly, or build a new store over it.

- `Apply` now returns `ErrSensitiveLeak` for a key that a sensitive source holds under a name with a dot in it, as it already did for a nested one.

- The message for a value outside a field's `enum` is now `this value is not allowed`, with the allowed values in the hint. Code that matches the whole old message needs changing.

### Bug Fixes

- **deps**: update module gitlab.com/phpboyscout/go/yamldoc to v0.10.2 ([d1e8611](https://gitlab.com/phpboyscout/go/config/-/commit/d1e8611fe0323c5431e3432b35704899902d8cac))
- **watch**: keep watching a file that goes away and comes back ([bbef483](https://gitlab.com/phpboyscout/go/config/-/commit/bbef483e105f1a19a19e220cdef5f9cd1b79be62))
- **store**: account for every source in ErrPartialCommit ([90815f0](https://gitlab.com/phpboyscout/go/config/-/commit/90815f0a1094991cd037484f990c68e9711a047d))
- match a sensitive source's keys by their full path ([3fa9844](https://gitlab.com/phpboyscout/go/config/-/commit/3fa9844c099578fc77c29e387c1698ee0e7b0d4d))
- **validate**: word an enum failure like the others ([c9bb022](https://gitlab.com/phpboyscout/go/config/-/commit/c9bb0227f92dfcffbda89e0ca1f53d8e163d815d))
- **deps**: update module gitlab.com/phpboyscout/go/errors to v0.4.2 ([a65698c](https://gitlab.com/phpboyscout/go/config/-/commit/a65698c112c4d8b00c8b4cc734fe10f75823fed9))

## [v0.24.0](https://gitlab.com/phpboyscout/go/config/-/releases/v0.24.0)

[Compare to previous version](https://gitlab.com/phpboyscout/go/config/-/compare/v0.23.0...v0.24.0)

### Notes

- The temporary file beside a config file being written is now named `<target>.<random>.yamldoc-tmp`. The suffix is unchanged.

- After a rejected reload or a failed write, a later write to a source somebody else has changed returns `ErrConflict` instead of overwriting their change. If their change is what makes the configuration invalid, fix the source directly or build a new store over it.

- A write to a key a `Filtered` source denies now goes to the next writable layer, as documented. With no such layer it fails with `ErrNoWritableLayer`, and pinned to the filtered source it fails with `ErrInvalidTarget`. An allow list is held to the same rule.

- A write that breaks a `Constrained` source's rules is refused with `ErrForbiddenKey` or `ErrInvalidConfig` in every case, including when a whole section is set. `Remove` of a forbidden key now works, so an invalid file can be repaired.

- Some writes that should have returned `ErrSensitiveLeak` were accepted, and now return it: through a nested store, and when a whole section is set at once.

- `Store.ApplyWithReport` writes exactly as `Apply` does, and also returns the SHA-256 of each file before and after the write, so a tool that keeps file hashes no longer has to read the file again.

### Features

- report the hash of each file a write replaced ([430fa99](https://gitlab.com/phpboyscout/go/config/-/commit/430fa990e5d2add1602df23f1ff96e05512f1261))

### Bug Fixes

- **deps**: update go modules ([a3ae8d7](https://gitlab.com/phpboyscout/go/config/-/commit/a3ae8d7d7795043f11a95fbee9f009e9aef3b9d7))
- **write**: give each staged file a random name ([27eb0c9](https://gitlab.com/phpboyscout/go/config/-/commit/27eb0c99c8464f217f2cd46d6fc9c72d9c4d24bc))
- **store**: refuse a write over content the store read but rejected ([300fc80](https://gitlab.com/phpboyscout/go/config/-/commit/300fc80bcb37fd9eb24e5ec0ff7d96bda2388c4f))
- **store**: apply a filter to writes as it is applied to reads ([f61b733](https://gitlab.com/phpboyscout/go/config/-/commit/f61b73378c6bd5a0a24632b8fd0dfa20b938e022))
- **store**: hold every write to its source's constraints ([a50e1ba](https://gitlab.com/phpboyscout/go/config/-/commit/a50e1ba5ff63ba9bdcefd8a9b3df543aae0ed9cc))
- **store**: judge ErrSensitiveLeak by layer and by the values written ([0c8bac8](https://gitlab.com/phpboyscout/go/config/-/commit/0c8bac8882032ef49ba64769270b95ecfcf8b429))
- refuse to write an edit reverted while Apply runs ([299efa7](https://gitlab.com/phpboyscout/go/config/-/commit/299efa70f76d959309d9c2807ebb8d9d09e9c969))
- start a new YAML file at its first key ([e307302](https://gitlab.com/phpboyscout/go/config/-/commit/e3073029559cbacab96e7312a8a6ac4d0693e021))
- refuse one write through two names for the same file ([8f3ac4c](https://gitlab.com/phpboyscout/go/config/-/commit/8f3ac4cb315f524b0a9784e76b6d1ed14894ef8d))

## [v0.23.0](https://gitlab.com/phpboyscout/go/config/-/releases/v0.23.0)

[Compare to previous version](https://gitlab.com/phpboyscout/go/config/-/compare/v0.22.2...v0.23.0)

### Notes

- Flag support moved to its own package, `gitlab.com/phpboyscout/go/config/cliflags`, so a program that only reads configuration no longer builds pflag. Behaviour is unchanged, but callers must rename and add the import:

  | Before | After |
  |---|---|
  | `config.WithFlags(fs, opts...)` | `cliflags.With(fs, opts...)` |
  | `config.NewFlagBackend(fs, opts...)` | `cliflags.NewBackend(fs, opts...)` |
  | `config.BindFlag(name, key)` | `cliflags.Bind(name, key)` |
  | `config.FlagOption` | `cliflags.Option` |

  A tool built on go-tool-base must wait for the go-tool-base release that uses the new package before taking this version.

- `MatchPattern` and `ValidatePattern` apply the filters' key rule without a store. A malformed `Allow`, `Deny` or `Forbid` pattern (a blank segment, `**` before the last segment, or `*` inside a segment) now stops the store loading with `ErrInvalidPattern`; to cover everything beneath a section, end the pattern with `.**`.

### Features

- move flag support into the cliflags package ([00918f8](https://gitlab.com/phpboyscout/go/config/-/commit/00918f818ef0b5347855432243e3b7dff05488a7))
- export the filter pattern matcher and refuse malformed patterns ([871ad70](https://gitlab.com/phpboyscout/go/config/-/commit/871ad700b2d428b44042638082bef77afe8a1dcf))

## [v0.22.2](https://gitlab.com/phpboyscout/go/config/-/releases/v0.22.2)

[Compare to previous version](https://gitlab.com/phpboyscout/go/config/-/compare/v0.22.1...v0.22.2)

### Notes

- Security fix: a source bounded by `Deny` or `Forbid` could still set the bounded value in a decoded struct (`Unmarshal`, `UnmarshalKey` and the typed sections), through a key spelled with an unusual Unicode letter. Struct fields are now filled only by keys the Store itself treats as the same, so a decode and `GetString` always agree. Upgrade if you use either to hold back a key from a source someone less trusted can write to.

### Bug Fixes

- fill struct fields by the Store's own key rule ([ba27c9a](https://gitlab.com/phpboyscout/go/config/-/commit/ba27c9a08d9ce45a4e6f32dbd493b138344daaf4))

## [v0.22.1](https://gitlab.com/phpboyscout/go/config/-/releases/v0.22.1)

[Compare to previous version](https://gitlab.com/phpboyscout/go/config/-/compare/v0.22.0...v0.22.1)

### Bug Fixes

- **deps**: update module gitlab.com/phpboyscout/go/yamldoc to v0.10.1 ([9b930c5](https://gitlab.com/phpboyscout/go/config/-/commit/9b930c5b519b26443f64b7a2a5880d9a50c4af16))

## [v0.22.0](https://gitlab.com/phpboyscout/go/config/-/releases/v0.22.0)

[Compare to previous version](https://gitlab.com/phpboyscout/go/config/-/compare/v0.21.4...v0.22.0)

### Notes

- Before this release an empty or whitespace-only key also showed up in its parent's map, so `Get` on the parent, or decoding it into a map, returned a stray `""` or `" "` entry; with such keys now refused in files and skipped in environment variables and flags, that entry no longer appears.

- A key made only of whitespace, such as `" ": 1`, is now treated as an empty key: a file holding one at any depth is refused at load with `ErrEmptyKey`, and an environment variable or flag yielding one is skipped. Such a file used to load: at the top level the value was unreachable, and nested it was reachable only through a fragile whitespace path such as `server. `, which no longer works, so rename the key before upgrading.

- An environment variable or flag whose name would yield an empty key, such as `MYTOOL_SERVER__PORT` (the double-underscore nesting other tools use), `MYTOOL_FOO_` or `--server--port`, is skipped rather than refused with `ErrEmptyKey`, and contributes nothing; before this release such a name added an empty key no path could read, and could turn the value beneath it into a map, so `MYTOOL_FOO_` beside `foo: 1` made `foo` read as a map rather than `1`. Use single underscores.

- A source holding an empty key (`"": 3`) at any depth is now refused at load with the new `config.ErrEmptyKey`, which names the source and where the key sits; such a file used to load, with a value no path could read. Remove the key, or give it a name, before upgrading.

- `Layer.Leaves()` yields one layer's leaf paths and values, in `Snapshot.Keys` order and by the same leaf rule, so a caller comparing layers no longer walks `Layer.Values` by hand.

- Values are now decoded with go.yaml.in/yaml v4, and every document that loaded before decodes to the same values. A parse error is worded differently ("construct errors" for "unmarshal errors", "cannot construct" for "cannot unmarshal" or "cannot decode") and more often names its line, so match on `config.ErrBackendParse`, not the message. v4 also accepts two shapes v3 refused: a document after a `...` end marker with no `---`, which YAML 1.2 allows, and, from a `NewReaderBackend` source only, an implicit key longer than 1024 characters.

### Features

- refuse a layer holding an empty key ([11c262a](https://gitlab.com/phpboyscout/go/config/-/commit/11c262a03ce48af93f77fad1d96547bb73fe823d))
- enumerate one layer's leaves with Layer.Leaves ([a82c005](https://gitlab.com/phpboyscout/go/config/-/commit/a82c005a4bac7b55dbf5748a1f1c3427267b6bf8))

### Bug Fixes

- **deps**: update module github.com/spf13/afero to v1.16.1 ([1094e6c](https://gitlab.com/phpboyscout/go/config/-/commit/1094e6c2c0c35d5ae5bc92d7bdae6aa83946b651))
- **deps**: update module github.com/spf13/afero to v1.16.0 ([4dcc1c8](https://gitlab.com/phpboyscout/go/config/-/commit/4dcc1c81fa94ef108a5fa06f19a771f8d02194cc))
- treat a whitespace-only key as an empty one ([78d5cc8](https://gitlab.com/phpboyscout/go/config/-/commit/78d5cc8c02b1ab2c2fbea4eeb726746be1000a32))
- skip an env var or flag whose name would yield an empty key ([3d98e74](https://gitlab.com/phpboyscout/go/config/-/commit/3d98e744e5230bb5e85e79a2594d9b00a245fff5))
- **deps**: decode values with go.yaml.in/yaml v4 ([e9f10ee](https://gitlab.com/phpboyscout/go/config/-/commit/e9f10eea79fa48eeee3772341f00c6fc3b8fb35e))
- **deps**: update go modules ([a601ebe](https://gitlab.com/phpboyscout/go/config/-/commit/a601ebea1b7bb5fba029e1ea737654dabb6244f0))
- **deps**: update module github.com/spf13/pflag to v1.1.0 ([33e17e6](https://gitlab.com/phpboyscout/go/config/-/commit/33e17e6ed3fffc8e14576aba3214613309522de5))

## [v0.21.4](https://gitlab.com/phpboyscout/go/config/-/releases/v0.21.4)

[Compare to previous version](https://gitlab.com/phpboyscout/go/config/-/compare/v0.21.3...v0.21.4)

### Bug Fixes

- **deps**: take go/yamldoc v0.9.1 ([e99f25a](https://gitlab.com/phpboyscout/go/config/-/commit/e99f25af1bf85f8fd9a63416c79e9626db464a64))
- **deps**: update phpboyscout modules ([3bd280e](https://gitlab.com/phpboyscout/go/config/-/commit/3bd280e25c33996e774d461b17d3bb0596b8229e))

## [v0.21.3](https://gitlab.com/phpboyscout/go/config/-/releases/v0.21.3)

[Compare to previous version](https://gitlab.com/phpboyscout/go/config/-/compare/v0.21.2...v0.21.3)

### Bug Fixes

- **deps**: update module gitlab.com/phpboyscout/go/yamldoc to v0.9.0 ([05b8253](https://gitlab.com/phpboyscout/go/config/-/commit/05b825304c6591ea9c5f48435c68b54222c02245))

## [v0.21.2](https://gitlab.com/phpboyscout/go/config/-/releases/v0.21.2)

[Compare to previous version](https://gitlab.com/phpboyscout/go/config/-/compare/v0.21.1...v0.21.2)

### Notes

- An explicit `WithPollInterval(2 * time.Second)` now overrides a backend's or filesystem's `PollIntervalHinter` cadence, as any other explicit interval already did. `NewWatcher` now adopts a filesystem's hint only when passed a non-positive interval; a caller passing `DefaultPollInterval` to mean "no preference" should pass 0 instead.

### Bug Fixes

- list a mixed-case Sub view's keys in a folded Store ([cf69357](https://gitlab.com/phpboyscout/go/config/-/commit/cf69357e51f67e3598b80df543dc6fa9193d8a47))
- honour an explicit 2s poll interval over a backend's hint ([5d12e7c](https://gitlab.com/phpboyscout/go/config/-/commit/5d12e7cec40521b13e41fb721ebdad8268727a8a))

## [v0.21.1](https://gitlab.com/phpboyscout/go/config/-/releases/v0.21.1)

[Compare to previous version](https://gitlab.com/phpboyscout/go/config/-/compare/v0.21.0...v0.21.1)

### Bug Fixes

- **deps**: update module gitlab.com/phpboyscout/go/yamldoc to v0.8.0 ([acadf7d](https://gitlab.com/phpboyscout/go/config/-/commit/acadf7d91d3edfdc79232c8725908c3a83c96e86))

## [v0.21.0](https://gitlab.com/phpboyscout/go/config/-/releases/v0.21.0)

[Compare to previous version](https://gitlab.com/phpboyscout/go/config/-/compare/v0.20.1...v0.21.0)

### Notes

- A source holding two spellings of one key, such as `port` and `Port` in one file, now fails to load with `config.ErrKeyCollision`, even when the two values agree. It used to load with whichever spelling won a random draw. `NewStore` returns the error with no store, unlike `ErrInvalidConfig`, so a program that tolerates `ErrInvalidConfig` at start-up still stops on such a file; a reload is rejected and the last good configuration stays live. Fix the source by removing one spelling. Separately, a write to an existing key now edits it in the spelling the source already uses, so writing `server.port` where a key-value store, a JSON, TOML or HCL file, or keychain holds `Server.Port` updates that key instead of adding `server.port` beside it, and removing it in another case now removes it.

- Nesting the same store twice is now refused with `config.ErrCyclicStore` at construction however each copy is nested. Before, a copy nested with `NestedPromotable`, or wrapped in `Filtered` or `Constrained`, either failed later with `ErrDuplicateLayer` or, for a promotable store, loaded with its layers at two precedences.

- Filter and constraint patterns now match keys in any case. A `Deny` or `Allow` pattern given to `config.Filtered` matches every spelling of the key it names, and a write in another spelling of a key that a filter hides on a sensitive backend is now refused with `ErrSensitiveLeak`. A `Forbid` pattern containing an upper-case letter used to match nothing and now takes effect, so a source supplying such a key fails to load.

### Features

- add WithCaseSensitiveKeys, a Store that keeps every key as spelled ([8bf102f](https://gitlab.com/phpboyscout/go/config/-/commit/8bf102fae74cd7b10729320cb030a12a5beb91df))
- refuse a layer whose keys collide, and write in the layer's spelling ([68a1ee2](https://gitlab.com/phpboyscout/go/config/-/commit/68a1ee236013a493ceaf577ac4d0d51a9c91e6ec))

### Bug Fixes

- **deps**: update module gitlab.com/phpboyscout/go/yamldoc to v0.7.0 ([ffb6f5f](https://gitlab.com/phpboyscout/go/config/-/commit/ffb6f5f492b60aa02452ef7706f7bb6310f0b090))
- refuse a nested store twice however it is wrapped ([e96692b](https://gitlab.com/phpboyscout/go/config/-/commit/e96692b10b784988cc6af8bca03e9acd5ab057cf))
- match filter and constraint patterns in any case ([dc44b7b](https://gitlab.com/phpboyscout/go/config/-/commit/dc44b7bc3bcaadb9348dd99edec51351d034387c))

## [v0.20.1](https://gitlab.com/phpboyscout/go/config/-/releases/v0.20.1)

[Compare to previous version](https://gitlab.com/phpboyscout/go/config/-/compare/v0.20.0...v0.20.1)

### Notes

- Loading a configuration containing a large map no longer takes time quadratic
  in its size (40,000 keys: 7.4 s down to 55 ms through config-json). `Keys()`
  now reliably lists a key containing a literal dot when a sibling key names its
  prefix, where it previously dropped some of them at random on each load.

### Bug Fixes

- prune provenance only when a scalar replaces a subtree ([217e532](https://gitlab.com/phpboyscout/go/config/-/commit/217e5321ea0c7b22e9b4aaca1b64e7b4a0049e15))

## [v0.20.0](https://gitlab.com/phpboyscout/go/config/-/releases/v0.20.0)

[Compare to previous version](https://gitlab.com/phpboyscout/go/config/-/compare/v0.19.0...v0.20.0)

### Notes

- `DefinedIn(path)` replaces `Shadowed(path)` on `Snapshot`, `View` and `Reader`:
  the same list (every layer defining the path, winner last) under a name that
  says so. `Shadowed` still works and is deprecated until 1.0. A type of your own
  implementing `config.Reader` needs a `DefinedIn` method; the generated mocks
  already have one.

### Features

- name the whole provenance chain DefinedIn ([22ef135](https://gitlab.com/phpboyscout/go/config/-/commit/22ef13587982e7adb1b5c6dcd1b56c559a61de3d))

## [v0.19.0](https://gitlab.com/phpboyscout/go/config/-/releases/v0.19.0)

[Compare to previous version](https://gitlab.com/phpboyscout/go/config/-/compare/v0.18.0...v0.19.0)

### Notes

- A file watch stopped at the moment it fell back from native notification to
  polling could leave a poller running for the life of the caller's context.
  It no longer starts one.

- `Filtered` and `Constrained` now forward everything the store asks a backend
  about. Composing them could previously lose the sensitive-key guard (a secret
  a filter hid became writable into a plain file), make a promotable nested
  store routable, skip a constraint, or drop watch-error reporting.

- `Store.Close` and `WithCloser` let a store release what it was handed: pass an
  owned backend or filesystem (the GCP adapters' `Default` and `FromOptions`,
  `config-sftp`'s `FromSSH`) to `WithCloser`, and closing the store closes it.
  Close stops the store's watches, waits for a reload or write in progress, and
  only then closes. A closed store keeps answering reads; reloading, writing and
  watching return the new `ErrStoreClosed`.

- Releases are announced to the estate's release feed.

### Features

- let a Store close what it was handed ([2fab1ae](https://gitlab.com/phpboyscout/go/config/-/commit/2fab1ae23ae93736af90b685b2cb1d12af96e4cd))

### Bug Fixes

- start no poll watch once a file watch has stopped ([21f6590](https://gitlab.com/phpboyscout/go/config/-/commit/21f65901433c25dfaaacee798f9be70a203972e5))
- forward what the Store asks about through Filtered and Constrained ([bf6a596](https://gitlab.com/phpboyscout/go/config/-/commit/bf6a596f878a24ac5212be00dbbf3dfaec7ad51f))
- **deps**: update module gitlab.com/phpboyscout/go/yamldoc to v0.6.1 ([54d1b4c](https://gitlab.com/phpboyscout/go/config/-/commit/54d1b4c2e43562d07333da62c91e738d9ef9be55))

## [v0.18.0](https://gitlab.com/phpboyscout/go/config/-/releases/v0.18.0)

[Compare to previous version](https://gitlab.com/phpboyscout/go/config/-/compare/v0.17.3...v0.18.0)

### Notes

- `ErrBackendUnsafe` now names each problem with its line and column, for example `config: source cannot be safely edited: bad.yaml: 2:13 alias has no prior anchor in this document`, instead of a summary sentinel alone.

- YAML writes now preserve every byte outside the edit, including comment
  alignment and blank lines, and a pretty-printed JSON file keeps its layout
  on a core write. `ErrBackendUnsafe` now means a document that parses but
  does not validate (a dangling alias, a duplicated key); a multi-line flow
  collection with comments is edited like any other. Invisible and bidi
  characters are escaped in values this module writes; values already in
  the file are left exactly as they were.

### Features

- name each problem and its position in an unsafe-document error ([ca3a81a](https://gitlab.com/phpboyscout/go/config/-/commit/ca3a81a621404dfdeb30c37d917f81be4c99d6ce))
- edit YAML through yamldoc's owned engine ([ff9a08a](https://gitlab.com/phpboyscout/go/config/-/commit/ff9a08a8fbd4e6da69f00734db6f02a1a49346cb))

### Bug Fixes

- **ci**: point the release-branch rules at colophon's branch ([c19b20d](https://gitlab.com/phpboyscout/go/config/-/commit/c19b20d6cdd710c9197e8a9cb8a661b21728a9a6))
- **deps**: require yamldoc v0.6.0, the owned engine ([d89782c](https://gitlab.com/phpboyscout/go/config/-/commit/d89782c9ca33e5397def6b4cc171e477ac610f55))
- **deps**: update module gitlab.com/phpboyscout/go/yamldoc to v0.5.1 ([2eef380](https://gitlab.com/phpboyscout/go/config/-/commit/2eef38041749f9ebe9c2ec681d268ec00a316d50))
- **deps**: update module gitlab.com/phpboyscout/go/yamldoc to v0.4.0 ([ed4033c](https://gitlab.com/phpboyscout/go/config/-/commit/ed4033c35808c7db6df5eab930ee56fea1e95074))
- **deps**: update module gitlab.com/phpboyscout/go/yamldoc to v0.3.0 ([9f07ef0](https://gitlab.com/phpboyscout/go/config/-/commit/9f07ef01b6a6a984847c0dce608ec99c6b5796b2))
- **deps**: update module gitlab.com/phpboyscout/go/yamldoc to v0.2.2 ([8a5e945](https://gitlab.com/phpboyscout/go/config/-/commit/8a5e945d712e04808384749a3d5456babee2e0e0))

## [v0.17.3](https://gitlab.com/phpboyscout/go/config/-/releases/v0.17.3)

[Compare to previous version](https://gitlab.com/phpboyscout/go/config/-/compare/v0.17.2...v0.17.3)

### Bug Fixes

- **deps**: update module github.com/stretchr/testify to v1.12.1 ([4c2402c](https://gitlab.com/phpboyscout/go/config/-/commit/4c2402cac2d4d2c0f7727afd9d9a869669dbe185))
- **deps**: update module gitlab.com/phpboyscout/go/errors to v0.3.0 ([518ec8d](https://gitlab.com/phpboyscout/go/config/-/commit/518ec8d2e1c373da22c53d37a61f5058aad49c30))

## [v0.17.2](https://gitlab.com/phpboyscout/go/config/-/releases/v0.17.2)

[Compare to previous version](https://gitlab.com/phpboyscout/go/config/-/compare/v0.17.1...v0.17.2)

### Bug Fixes

- **deps**: update module github.com/stretchr/testify to v1.12.0 ([80d57e3](https://gitlab.com/phpboyscout/go/config/-/commit/80d57e39ddc8e07f1c1176eceb6c19da290c1312))

## [v0.17.1](https://gitlab.com/phpboyscout/go/config/-/releases/v0.17.1)

[Compare to previous version](https://gitlab.com/phpboyscout/go/config/-/compare/v0.17.0...v0.17.1)

### Bug Fixes

- **backendconformance**: an empty source after heal is a pass, not a cached failure ([8cd7cd7](https://gitlab.com/phpboyscout/go/config/-/commit/8cd7cd73d29a994473fb46b1fe0104bf002bb92e))

## [v0.17.0](https://gitlab.com/phpboyscout/go/config/-/releases/v0.17.0)

[Compare to previous version](https://gitlab.com/phpboyscout/go/config/-/compare/v0.16.0...v0.17.0)

### Features

- **backendconformance**: assert the contract a self-connecting backend must meet ([4c446fc](https://gitlab.com/phpboyscout/go/config/-/commit/4c446fc1263caae826cca9ebcd42317f1e430573))

### Bug Fixes

- **deps**: require go 1.26.6 for the stdlib advisories ([571a6fb](https://gitlab.com/phpboyscout/go/config/-/commit/571a6fb5c4ca7efd086139062faf6da4e77ce8c3))
- **ci**: bump the cicd components to v0.36.0 for Go 1.26.6 ([9b01395](https://gitlab.com/phpboyscout/go/config/-/commit/9b013958a5950f83b7717e096275dabd1eb8b631))
- **docs**: the core reads JSON, so json.md was sending people to a module ([e717117](https://gitlab.com/phpboyscout/go/config/-/commit/e7171172b74cc60a8a8b9771f4d4defe11004e3f))

## [v0.16.0](https://gitlab.com/phpboyscout/go/config/-/releases/v0.16.0)

[Compare to previous version](https://gitlab.com/phpboyscout/go/config/-/compare/v0.15.0...v0.16.0)

### Features

- **provenance**: report every shadowed path in one call ([1d30f61](https://gitlab.com/phpboyscout/go/config/-/commit/1d30f61c9f73ce8da754b841f4286f0174db6521))

## [v0.15.0](https://gitlab.com/phpboyscout/go/config/-/releases/v0.15.0)

[Compare to previous version](https://gitlab.com/phpboyscout/go/config/-/compare/v0.14.0...v0.15.0)

### Features

- **validation**: give a refused write its own error ([bab24a7](https://gitlab.com/phpboyscout/go/config/-/commit/bab24a7248a5d0ddfe8f22201ea5443a737da43e))
- **validation**: name the component behind every validation failure ([31f59df](https://gitlab.com/phpboyscout/go/config/-/commit/31f59dfeb0d6edd250fdcba7739323d9ad773bbc))

## [v0.14.0](https://gitlab.com/phpboyscout/go/config/-/releases/v0.14.0)

[Compare to previous version](https://gitlab.com/phpboyscout/go/config/-/compare/v0.13.3...v0.14.0)

### Features

- **validation**: constrain what a source may contribute, and forbid keys ([c1d3787](https://gitlab.com/phpboyscout/go/config/-/commit/c1d37879b368a354ba3d0f61d5a05cea5f87ca48))
- **validation**: Schema names the concept; StructSchema is the tag-derived one ([44c8c5d](https://gitlab.com/phpboyscout/go/config/-/commit/44c8c5d38bdff64045c637cd8d78a83a36894b2b))
- **validation**: composable schemas with attributed results ([95e9a96](https://gitlab.com/phpboyscout/go/config/-/commit/95e9a96cc11652e29cc3809f317c2f981b0d8187))

## [v0.13.3](https://gitlab.com/phpboyscout/go/config/-/releases/v0.13.3)

[Compare to previous version](https://gitlab.com/phpboyscout/go/config/-/compare/v0.13.2...v0.13.3)

### Bug Fixes

- **deps**: update module gitlab.com/phpboyscout/go/yamldoc to v0.2.1 ([2305c41](https://gitlab.com/phpboyscout/go/config/-/commit/2305c412e536bbcc8c74a6e53033eed94f0df4d4))

## [v0.13.2](https://gitlab.com/phpboyscout/go/config/-/releases/v0.13.2)

[Compare to previous version](https://gitlab.com/phpboyscout/go/config/-/compare/v0.13.1...v0.13.2)

### Bug Fixes

- **deps**: update module gitlab.com/phpboyscout/go/errors to v0.2.0 ([238341c](https://gitlab.com/phpboyscout/go/config/-/commit/238341c432e40fb6c31b3d8de9ee4e83a592f7f3))

## [v0.13.1](https://gitlab.com/phpboyscout/go/config/-/releases/v0.13.1)

[Compare to previous version](https://gitlab.com/phpboyscout/go/config/-/compare/v0.13.0...v0.13.1)

### Bug Fixes

- **deps**: update module gitlab.com/phpboyscout/go/yamldoc to v0.2.0 ([ea6b6b9](https://gitlab.com/phpboyscout/go/config/-/commit/ea6b6b9a1cb23d71a1023b37d434898ab325649e))

## [v0.13.0](https://gitlab.com/phpboyscout/go/config/-/releases/v0.13.0)

[Compare to previous version](https://gitlab.com/phpboyscout/go/config/-/compare/v0.12.1...v0.13.0)

### Features

- adopt gitlab.com/phpboyscout/go/errors ([bcd16a1](https://gitlab.com/phpboyscout/go/config/-/commit/bcd16a19120db2bef03816f83ff740be0761642b))

### Bug Fixes

- **deps**: update module github.com/cucumber/godog to v0.16.0 ([a0aa495](https://gitlab.com/phpboyscout/go/config/-/commit/a0aa4953ea9c95df354d4158d5a8e05ca5825f82))

## [v0.12.1](https://gitlab.com/phpboyscout/go/config/-/releases/v0.12.1)

[Compare to previous version](https://gitlab.com/phpboyscout/go/config/-/compare/v0.12.0...v0.12.1)

### Bug Fixes

- **deps**: update go modules ([8538e9c](https://gitlab.com/phpboyscout/go/config/-/commit/8538e9cdc0d8bdd0c6fa4e406952934e1191f6d5))

## [v0.12.0](https://gitlab.com/phpboyscout/go/config/-/releases/v0.12.0)

[Compare to previous version](https://gitlab.com/phpboyscout/go/config/-/compare/v0.11.0...v0.12.0)

### Features

- **fs**: add DirLister, an optional interface for enumerating a directory ([82e23c0](https://gitlab.com/phpboyscout/go/config/-/commit/82e23c0d49c6fe761897a66a9dfda97493372b2e))

## [v0.11.0](https://gitlab.com/phpboyscout/go/config/-/releases/v0.11.0)

[Compare to previous version](https://gitlab.com/phpboyscout/go/config/-/compare/v0.10.0...v0.11.0)

### Features

- promote through a composed store, and pass the conformance gate ([23fc5ba](https://gitlab.com/phpboyscout/go/config/-/commit/23fc5ba61dd8d14ec7138a0a2c66ed591d119f12))
- compose stores, with the inner layers passing through as a block ([dabe80e](https://gitlab.com/phpboyscout/go/config/-/commit/dabe80e72191618359fa332bce1d87421081f295))
- bound a backend's key space with Allow and Deny ([7a32c13](https://gitlab.com/phpboyscout/go/config/-/commit/7a32c136b6c175e609041427b4391859434c475f))
- expose the layers a change can be pinned to ([aacd43e](https://gitlab.com/phpboyscout/go/config/-/commit/aacd43ec8e6bf26fafe8f63e2137d6597f0c1220))
- pin a write target with Set/Remove options ([1f29d8c](https://gitlab.com/phpboyscout/go/config/-/commit/1f29d8cdbe1624ffc810f515b69ace8842ac81ab))

### Bug Fixes

- undo a composed store's partial commit, and name the chain on failure ([134922c](https://gitlab.com/phpboyscout/go/config/-/commit/134922cef807be72b0f4309cb60652f1cdcd4c7f))
- find a write's backend by the layer it targets, not by scanning IDs ([a4907f2](https://gitlab.com/phpboyscout/go/config/-/commit/a4907f25308c70074f7c88f6068fa2c68be0b48a))
- resolve a pinned write target to the highest-precedence layer of that name ([0bee588](https://gitlab.com/phpboyscout/go/config/-/commit/0bee588c1309f44aa13fde8e6f8ff4c5c87e8cec))

## [v0.10.0](https://gitlab.com/phpboyscout/go/config/-/releases/v0.10.0)

[Compare to previous version](https://gitlab.com/phpboyscout/go/config/-/compare/v0.9.3...v0.10.0)

### Features

- **backendconformance**: let a backend declare a bounded key space ([5a2afad](https://gitlab.com/phpboyscout/go/config/-/commit/5a2afad6e5d6d00880692da32045d9dbecfced72))

### Bug Fixes

- **config**: drive backendconformance watch case with an explicit poll interval ([f33d225](https://gitlab.com/phpboyscout/go/config/-/commit/f33d2256b916fb20179219bd6d548c9efee8ec0f))

## [v0.9.3](https://gitlab.com/phpboyscout/go/config/-/releases/v0.9.3)

[Compare to previous version](https://gitlab.com/phpboyscout/go/config/-/compare/v0.9.2...v0.9.3)

### Bug Fixes

- **config**: harden core capability seams from the architectural review ([ed015e3](https://gitlab.com/phpboyscout/go/config/-/commit/ed015e34c7cd502c2c20ee61e452fe8114517bbd))

## [v0.9.2](https://gitlab.com/phpboyscout/go/config/-/releases/v0.9.2)

[Compare to previous version](https://gitlab.com/phpboyscout/go/config/-/compare/v0.9.1...v0.9.2)

### Bug Fixes

- **deps**: update module gitlab.com/phpboyscout/go/yamldoc to v0.1.4 ([3711661](https://gitlab.com/phpboyscout/go/config/-/commit/3711661ea75960ff58b401a16397fd4473d0598b))

## [v0.9.1](https://gitlab.com/phpboyscout/go/config/-/releases/v0.9.1)

[Compare to previous version](https://gitlab.com/phpboyscout/go/config/-/compare/v0.9.0...v0.9.1)

### Bug Fixes

- **store**: tolerate absent declared sources during Apply rebuild ([50d2b88](https://gitlab.com/phpboyscout/go/config/-/commit/50d2b88abb39793d13d7030b376865531f649398))

## [v0.9.0](https://gitlab.com/phpboyscout/go/config/-/releases/v0.9.0)

[Compare to previous version](https://gitlab.com/phpboyscout/go/config/-/compare/v0.8.0...v0.9.0)

### Features

- add the PollIntervalHinter optional interface ([493c56a](https://gitlab.com/phpboyscout/go/config/-/commit/493c56a70032d794136ce053ed70278e5b9c9a13))

## [v0.8.0](https://gitlab.com/phpboyscout/go/config/-/releases/v0.8.0)

[Compare to previous version](https://gitlab.com/phpboyscout/go/config/-/compare/v0.7.0...v0.8.0)

### Features

- add the ErrReadOnlyFS sentinel ([60ab581](https://gitlab.com/phpboyscout/go/config/-/commit/60ab581c17ffaf1ff50e7b9edd98c720bf19c9fe))

## [v0.7.0](https://gitlab.com/phpboyscout/go/config/-/releases/v0.7.0)

[Compare to previous version](https://gitlab.com/phpboyscout/go/config/-/compare/v0.6.0...v0.7.0)

### Features

- **backendconformance**: a sensitive read-only backend refuses the routed-beneath write ([0f98f10](https://gitlab.com/phpboyscout/go/config/-/commit/0f98f10e86d23954edce3b0b9256239c10e35a10))
- export the core YAML codec as YAMLCodec ([3cbe793](https://gitlab.com/phpboyscout/go/config/-/commit/3cbe793ba2d25074a71e7e19d6179ec6364da1d3))

## [v0.6.0](https://gitlab.com/phpboyscout/go/config/-/releases/v0.6.0)

[Compare to previous version](https://gitlab.com/phpboyscout/go/config/-/compare/v0.5.0...v0.6.0)

### Features

- **backendconformance**: add the shared backend-conformance suite ([828bdca](https://gitlab.com/phpboyscout/go/config/-/commit/828bdca6f4c03a164057efc1504e530640467a9c))
- **plan**: enforce Sensitive at the write path with ErrSensitiveLeak ([547ca9d](https://gitlab.com/phpboyscout/go/config/-/commit/547ca9d33dc4635aee6342ad5e761995acb30b37))

### Bug Fixes

- **deps**: bump golang.org/x/text to v0.40.0 ([94466bf](https://gitlab.com/phpboyscout/go/config/-/commit/94466bf43d157ab80c7e92ca1f27570f7bf27880))

## [v0.5.0](https://gitlab.com/phpboyscout/go/config/-/releases/v0.5.0)

[Compare to previous version](https://gitlab.com/phpboyscout/go/config/-/compare/v0.4.0...v0.5.0)

### Features

- **conformance**: add the exported conformance suite for codec adapters ([92e94e2](https://gitlab.com/phpboyscout/go/config/-/commit/92e94e263b73d0472270c1a83328fee559a97ddc))

## [v0.4.0](https://gitlab.com/phpboyscout/go/config/-/releases/v0.4.0)

[Compare to previous version](https://gitlab.com/phpboyscout/go/config/-/compare/v0.3.1...v0.4.0)

### Features

- **validate**: accept a Reader in ValidateStruct rather than a *View ([efb698f](https://gitlab.com/phpboyscout/go/config/-/commit/efb698f26fa8fac1e387a7215ead2af3b71dad7e))

## [v0.3.1](https://gitlab.com/phpboyscout/go/config/-/releases/v0.3.1)

[Compare to previous version](https://gitlab.com/phpboyscout/go/config/-/compare/v0.3.0...v0.3.1)

### Bug Fixes

- stop config.Dir leaking a descriptor per call ([a5fc5b3](https://gitlab.com/phpboyscout/go/config/-/commit/a5fc5b3a84b33756486962db4d9557ffb0088f73))

## [v0.3.0](https://gitlab.com/phpboyscout/go/config/-/releases/v0.3.0)

[Compare to previous version](https://gitlab.com/phpboyscout/go/config/-/compare/v0.2.0...v0.3.0)

### Features

- replace afero.Fs with a config.FS interface the module owns ([520dc49](https://gitlab.com/phpboyscout/go/config/-/commit/520dc4901e0205cc92881c2ed089fdac8da1b1e5))
- **watch**: coalesce foreign changes, completing D8 ([093cff4](https://gitlab.com/phpboyscout/go/config/-/commit/093cff438484b39c3b71dfc357f771519b9bfdd0))
- complete the typed read surface ([89d3f26](https://gitlab.com/phpboyscout/go/config/-/commit/89d3f26f55bf8e28c188d3bb6ebd55995a016c4a))
- **sections**: make Initial meaningful via a caller-triggered delivery ([81da208](https://gitlab.com/phpboyscout/go/config/-/commit/81da208a606310403f19fe70356adc19946450c0))
- **backend**: build the Watchable seam D11 names ([d69aaaf](https://gitlab.com/phpboyscout/go/config/-/commit/d69aaafd721f04efca24ab50fc7afb4109c852cb))
- **store**: add AddLayer, and reconcile four criteria with the code ([832d152](https://gitlab.com/phpboyscout/go/config/-/commit/832d152e53223eb792b1542166df0c9600a6489e))
- **test**: add the godog layer and fix two defects the audit found ([3d646ed](https://gitlab.com/phpboyscout/go/config/-/commit/3d646ed9517632f2e76acec89b46d3fd6620fd90))
- refuse configuration writes from inside an observer ([647853b](https://gitlab.com/phpboyscout/go/config/-/commit/647853b12441d0a2f78c9dbfc919e699dfe08bd1))
- **store**: add watching, with a polling fallback that always works ([fddcb11](https://gitlab.com/phpboyscout/go/config/-/commit/fddcb113fffbbc037f3bef9940683c5c0317d070))
- replace the viper-backed container with the Store ([1f5129c](https://gitlab.com/phpboyscout/go/config/-/commit/1f5129cbd52d2b9904c3c98ca449a79793b4bcd8))
- **store**: add environment and flag layers ([0771519](https://gitlab.com/phpboyscout/go/config/-/commit/0771519f5f55486d511a907838ce4a971bda4257))
- **store**: add the typed View over a snapshot ([69ae75e](https://gitlab.com/phpboyscout/go/config/-/commit/69ae75e0b2e03ecf4696ba7e7660b76b23be40a3))
- **store**: add Apply — comment-safe, layer-correct writes ([a10aced](https://gitlab.com/phpboyscout/go/config/-/commit/a10acedbb9386c5c488995f720d3e849937e6fa2))
- **store**: add write routing and the inspectable plan ([5696aec](https://gitlab.com/phpboyscout/go/config/-/commit/5696aec2b6610d1c139698ebb35f0915ac8e7ef4))
- **store**: add the Store and the file backend ([4895ff6](https://gitlab.com/phpboyscout/go/config/-/commit/4895ff69b53b1913ebab619e199d7a7c1763e127))
- **store**: add the immutable Snapshot ([6a2c0e6](https://gitlab.com/phpboyscout/go/config/-/commit/6a2c0e679d277837002bf6421f0698b9f00f9b0f))
- **store**: add layers, deep merge and per-key provenance ([ccaeb68](https://gitlab.com/phpboyscout/go/config/-/commit/ccaeb68af554b4421dd5021426c90bcef97af323))

### Bug Fixes

- render the document index for any multi-document source ([bc0735d](https://gitlab.com/phpboyscout/go/config/-/commit/bc0735d5f6eb4a436937455e0783e2aa462e24e9))
- order notification, and keep user values out of the value layer ([d29f461](https://gitlab.com/phpboyscout/go/config/-/commit/d29f4617a0babaaf1a09e77af075ee7b23d5a238))
- the last of the review findings ([7096bc8](https://gitlab.com/phpboyscout/go/config/-/commit/7096bc81d50b3f762d718e78099c8c83dd5d223d))
- **unmarshal**: one owner for struct-tag precedence ([d107484](https://gitlab.com/phpboyscout/go/config/-/commit/d107484060058e454a9df7fccb87e661a0ebd6f4))
- **sections**: reject a stale delivery, and settle atomically ([c2a6ae9](https://gitlab.com/phpboyscout/go/config/-/commit/c2a6ae9877ae55c79ef2caf99514866f6e47e0b7))
- **watch**: group paths by filesystem, and detect same-length edits ([880999f](https://gitlab.com/phpboyscout/go/config/-/commit/880999fe56629d511c5bcf39b49637acb381470c))
- withdraw only the failing layer, and report in-memory sources honestly ([95436b0](https://gitlab.com/phpboyscout/go/config/-/commit/95436b0a2cd09aec38cc0092d666bd8cd389dcd4))
- five more defects, including writes destroying symlinks ([911d475](https://gitlab.com/phpboyscout/go/config/-/commit/911d47554010dd6736c6b7d50d3b8a7cab19693d))
- five more defects from the recovered review candidates ([59559dc](https://gitlab.com/phpboyscout/go/config/-/commit/59559dc4393e620f9e9c60fad06db81ba9d6c50b))
- four defects the review raised but never adjudicated ([85b915d](https://gitlab.com/phpboyscout/go/config/-/commit/85b915d9ac450c1cdee1b669d4ff288fd16d040b))
- six defects found by code review ([2bcc69a](https://gitlab.com/phpboyscout/go/config/-/commit/2bcc69a2b68fe68d01dfb7455a60ea22773371f4))
- **validate**: accept typed values supplied as strings ([9d1f6b1](https://gitlab.com/phpboyscout/go/config/-/commit/9d1f6b13e5886360bfb65d2a76cc80505e9bfe44))
- **plan**: report shadowing for a target that does not exist yet ([8d1e77e](https://gitlab.com/phpboyscout/go/config/-/commit/8d1e77e59136fc644db5f3d19de03b0f0df56333))
- **store**: re-derive key-aware backends when building a candidate ([f6eba9e](https://gitlab.com/phpboyscout/go/config/-/commit/f6eba9e3ff6cadafe6ad095149b073c9e6e70cf4))
- **watch**: cover paths the operating system cannot watch ([afa46be](https://gitlab.com/phpboyscout/go/config/-/commit/afa46be41436c3d9e516f6e9d105266bef072526))
- **write**: restore the Store on rollback, and create files as block YAML ([dfda77b](https://gitlab.com/phpboyscout/go/config/-/commit/dfda77b3430be157ec041c128114fb77a6e06aeb))
- **watch**: keep native notification for rooted filesystems ([6bae1f3](https://gitlab.com/phpboyscout/go/config/-/commit/6bae1f3e5640503c466aa4fd5dcd6ab0cfa1e37d))

## [v0.2.0](https://gitlab.com/phpboyscout/go/config/-/releases/v0.2.0)

### Features

- **mocks**: rename the configmock package to mocks

## [v0.1.0](https://gitlab.com/phpboyscout/go/config/-/releases/v0.1.0)

### Features

- extract the configuration container from go-tool-base
