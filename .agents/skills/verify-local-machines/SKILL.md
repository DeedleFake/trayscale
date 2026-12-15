---
name: verify-local-machines
description: Check trayscale's small single-call state machines against their documented promises by running the real code on every input up to a bound, covering listmodels.UpdateStrings's three-state membership diff on a real GtkStringList, locale.SanitizeEnvironment's environment rewrite checked against the real libc, and metadata.ReleaseNotes's token loop on the embedded metainfo. Use when a change touches internal/listmodels/listmodels.go, internal/locale/locale.go's SanitizeEnvironment or the libc locale helpers, internal/metadata/metadata.go's ReleaseNotes, tokens, or writeToken, or the metainfo's release layout, or when running /verify-local-machines.
---

# Verify the small local state machines

Three functions in trayscale each run a small state machine inside one call:

- `listmodels.UpdateStrings` marks each wanted string `unwanted`, `wanted`, or `inModel`, removes entries backwards so no index shifts, then appends what is missing. Its callers keep dropdown and list models in sync, so a kept entry must stay the same `GtkStringObject` or a selection on it resets.
- `locale.SanitizeEnvironment` runs before `gtk.Init`. When `LC_ALL`, `LC_MESSAGES`, `LC_CTYPE`, or `LANG` names a locale libc doesn't have, it copies the language into `LANGUAGE` and points `LC_ALL` at a C UTF-8 locale. If it gets this wrong, glibc warns and GTK can hang at startup, or the UI comes up in the wrong language.
- `metadata.ReleaseNotes` walks the embedded metainfo's XML tokens: it finds the first `<release>`, writes its `<description>`, and stops. The About dialog shows the result.

Each harness runs the real function on every input up to its bound and compares the result with the function's doc comment or with an independent reading of the same data. The harness files live in `harness/pkg/internal/<package>/` and are added to each package with `go test -overlay` by `.agents/fv/fv-harness`, so `go test ./...` never builds them.

## Run it

From the repo root:

```bash
.agents/skills/verify-local-machines/scripts/check-local-machines
```

It needs Go with cgo and GTK 4 (no display). All three harnesses take about 3 seconds together. `--only PROPERTY` runs the one harness that has the property and stops at its first failure. Output goes to `out/`.

## What it checks

| Property | Plain meaning | Harm when broken |
|---|---|---|
| `StringsMatchDoc` | `UpdateStrings` leaves the entries of the model that `s` yields, in their order, followed by the new values of `s`, once each, in `s`'s order. | A dropdown lists a removed profile or exit node, or lists one twice. |
| `KeptEntriesNotReplaced` | Every entry `UpdateStrings` keeps is the same `GtkStringObject` it was before. | A dropdown's selection jumps or resets on every update. |
| `SequenceReadOnce` | `UpdateStrings` reads `s` once, as its doc comment promises. | A single-pass sequence yields nothing the second time, and the model empties. |
| `LibcLoadsLocale` | After `SanitizeEnvironment`, `setlocale(LC_ALL, "")` succeeds in the real libc. | glibc prints "Cannot set LC_* to default locale" and GTK can hang at startup. |
| `UILanguageKept` | The language gettext would pick (`LANGUAGE`, then `LC_ALL`, `LC_MESSAGES`, `LANG`) is the literal tag for that locale, before and after `SanitizeEnvironment`. | The UI comes up in English for a user who asked for Japanese. |
| `NoopWhenSupported` | When libc has every locale named, `SanitizeEnvironment` changes nothing. | A working locale setup is replaced with C.UTF-8, and dates and numbers lose their format. |
| `NewestReleaseVersion` | `ReleaseNotes` returns the version of the first `<release>` in the metainfo. | The About dialog names the wrong release. |
| `NewestReleaseNotes` | The notes `ReleaseNotes` returns have the same elements and text as that release's `<description>`, read with `encoding/xml`'s struct mapping. | The About dialog shows notes from another release, or loses some. |

## Read the result

- `PASS` lists the properties that held for every input up to the bound.
- `FAIL <property>` is a new break. The line under it names the input and what came out.
- `KNOWN FINDING still present` is for findings listed in a harness's `fvNewProps` call. There are none now.
- `TOOL ERROR` means a harness skipped or did not build. Read `out/harness/run.out`. The locale harness skips when cgo is off, because the no-cgo `setLocaleAll` stub can't load a locale, and when every test locale is generated on the machine.
- `covered code changed since sync commit` lists the files below that changed. Recheck the harnesses against them, then move the sync commit.

## Bounds

- `UpdateStrings`: every model of 0 to 3 entries and every `s` of 0 to 4 values over `a`, `b`, `c`, `d`, duplicates included on both sides. That is 28,985 pairs.
- `SanitizeEnvironment`: every combination of unset, `C`, `C.UTF-8`, `en_US.UTF-8`, `ja`, `ja_JP.UTF-8`, and `de_DE@euro` across `LANGUAGE`, `LC_ALL`, `LC_MESSAGES`, `LC_CTYPE`, and `LANG`, which is 16,807 environments. `UILanguageKept` does not call `languageFromLocale`. Each locale string has a literal tag: none for empty and the C locales (`C`, `C.UTF-8`, `C.utf8`, `c.utf8`), `en_US` for `en_US.UTF-8`, `ja` for `ja`, `ja_JP` for `ja_JP.UTF-8`, and `de_DE` for `de_DE@euro`. The check also feeds `pt-BR` and `de_DE.UTF-8@euro`, which that value list does not generate, and requires the tags `pt_BR` and `de_DE`. A rewritten preference must be that tag. An unchanged preference string keeps the tag the table gives it. The harness asks `libcSupports` which of them this machine has and prints the split. The run is only meaningful when some are missing, as `ja` is on most systems.
- `ReleaseNotes`: the embedded `dev.deedles.Trayscale.metainfo.xml`, which is its only input. Other metainfo layouts are not checked, because `trayscale.Assets` is a fixed `embed.FS` and the harness can't swap it without a hook in product code. Run this check after the release script edits the metainfo.

Not covered here:

- `BindGettext` and `ensureGettextLocale`, which write catalogs and a synthetic locale under the user's cache directory and set `LOCPATH`. They are a fixed sequence of file writes, not a branching machine, and `bind_test.go` covers them.
- `SanitizeEnvironment` also resets an unsupported `LANG` even though `LC_ALL` already overrides it for this process. No property here needs that, so a break that removes it passes.
- `gutil.ExpanderRowListBox` walks one fixed libadwaita widget tree. It has one input, `MullvadPage` calls it for each country row, and `/verify-mullvad-page`'s harness builds those rows, so a change in libadwaita's tree panics there. It gets no property of its own.

## Break tests

```bash
.agents/fv/run-breaks verify-local-machines
```

Each line of `breaks.tsv` changes the real code in a scratch worktree and must make its property fail:

| Break test | Mutation | Must fail |
|---|---|---|
| `strings-forward-removal` | The removal pass walks forward, so a removal shifts the next entry | `StringsMatchDoc` |
| `strings-duplicate-append` | The append pass doesn't skip values already in the model | `StringsMatchDoc` |
| `strings-recreate-kept` | The removal pass removes every entry, so kept ones are appended again | `KeptEntriesNotReplaced` |
| `strings-read-twice` | `UpdateStrings` reads `s` a second time | `SequenceReadOnce` |
| `locale-no-lc-all` | `SanitizeEnvironment` doesn't set `LC_ALL` to the fallback | `LibcLoadsLocale` |
| `locale-no-language-copy` | `SanitizeEnvironment` doesn't copy the language into `LANGUAGE` | `UILanguageKept` |
| `locale-empty-language-tag` | `languageFromLocale` returns no tag | `UILanguageKept` |
| `locale-always-sanitize` | `SanitizeEnvironment` rewrites the environment even when every locale exists | `NoopWhenSupported` |
| `notes-no-stop` | `ReleaseNotes` keeps going after the first release's description | `NewestReleaseVersion` |
| `notes-stop-at-app-description` | `ReleaseNotes` stops at the app's own `<description>`, before any release | `NewestReleaseVersion` |
| `notes-drop-text` | `writeToken` drops text | `NewestReleaseNotes` |

## Keep it in step

Sync commit: `a49ed4b`

Move the sync commit only after you confirm, at the new commit, that the harnesses still describe the code below. The script lists covered files changed since the sync commit. The repo squash merges, so after a PR that moved the sync commit merges, set it to the merge commit on `master`.

- `internal/listmodels/listmodels.go`: `UpdateStrings`, `StringsBackward`, `StringsForward`, `unwanted`, `wanted`, `inModel`
- `internal/locale/locale.go`: `SanitizeEnvironment`, `needsLocaleSanitize`, `firstEnv`, `languageFromLocale`, `libcLocales`, `libcSupports`, `localeMatchNames`, `normalizeLocaleName`, `fallbackLibcLocale`, `isCLocale`
- `internal/locale/gettext_cgo.go`: `setLocaleAll`
- `internal/metadata/metadata.go`: `ReleaseNotes`, `tokens`, `writeToken`
- `dev.deedles.Trayscale.metainfo.xml`: the `<releases>` layout
