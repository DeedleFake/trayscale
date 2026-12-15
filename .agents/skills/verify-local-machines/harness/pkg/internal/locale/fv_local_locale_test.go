package locale

import (
	"fmt"
	"os"
	"strings"
	"testing"
)

// fvLocaleVars are the variables SanitizeEnvironment reads or writes.
var fvLocaleVars = []string{"LANGUAGE", "LC_ALL", "LC_MESSAGES", "LC_CTYPE", "LANG"}

// fvLocaleValues are the values each variable takes: unset, the C
// locales, a locale this system has, a bare language code, and full
// names with no generated locale. The harness checks which of them
// libc has, so the run doesn't depend on the system's list.
var fvLocaleValues = []string{"", "C", "C.UTF-8", "en_US.UTF-8", "ja", "ja_JP.UTF-8", "de_DE@euro"}

type fvEnv map[string]string

func (e fvEnv) String() string {
	var b strings.Builder
	for _, k := range fvLocaleVars {
		if v := e[k]; v != "" {
			fmt.Fprintf(&b, "%v=%v ", k, v)
		}
	}
	if b.Len() == 0 {
		return "(none set)"
	}
	return strings.TrimSpace(b.String())
}

func fvSetEnv(e fvEnv) {
	for _, k := range fvLocaleVars {
		if v := e[k]; v != "" {
			os.Setenv(k, v)
		} else {
			os.Unsetenv(k)
		}
	}
}

func fvReadEnv() fvEnv {
	e := fvEnv{}
	for _, k := range fvLocaleVars {
		e[k] = os.Getenv(k)
	}
	return e
}

// fvPref is the locale string gettext reads first: LANGUAGE, then
// LC_ALL, LC_MESSAGES, then LANG. LANGUAGE may list several tags
// separated by colons; gettext uses the first.
func fvPref(e fvEnv) (key, val string) {
	for _, k := range []string{"LANGUAGE", "LC_ALL", "LC_MESSAGES", "LANG"} {
		v := strings.TrimSpace(e[k])
		if v == "" {
			continue
		}
		if k == "LANGUAGE" {
			if i := strings.IndexByte(v, ':'); i >= 0 {
				v = strings.TrimSpace(v[:i])
			}
		}
		return k, v
	}
	return "", ""
}

// fvLiteralLanguage is the gettext language tag for a locale string
// this harness feeds. The tags are literals. UILanguageKept does not
// call languageFromLocale, so a wrong body of that function cannot
// agree with itself.
func fvLiteralLanguage(raw string) (string, bool) {
	switch raw {
	case "", "C", "C.UTF-8", "C.utf8", "c.utf8":
		return "", true
	case "en_US.UTF-8":
		return "en_US", true
	case "ja":
		return "ja", true
	case "ja_JP.UTF-8":
		return "ja_JP", true
	case "de_DE@euro":
		return "de_DE", true
	case "pt-BR":
		return "pt_BR", true
	case "de_DE.UTF-8@euro":
		return "de_DE", true
	default:
		return "", false
	}
}

// fvNoLanguage reports whether raw is a literal C locale, which asks
// for no translations. C.utf8 and c.utf8 are fallbacks SanitizeEnvironment
// writes, not values the generator feeds.
func fvNoLanguage(raw string) bool {
	switch raw {
	case "", "C", "C.UTF-8", "C.utf8", "c.utf8":
		return true
	default:
		return false
	}
}

// fvCheckLanguage fails UILanguageKept unless the preference string is
// unchanged, the rewritten preference is exactly the literal tag, or a
// C fallback replaces a preference that already asked for no language.
func fvCheckLanguage(t *testing.T, p *fvProps, before, after fvEnv) {
	t.Helper()
	bKey, bVal := fvPref(before)
	aKey, aVal := fvPref(after)
	want, known := fvLiteralLanguage(bVal)
	if !known {
		t.Fatalf("UILanguageKept has no literal tag for %q (%v)", bVal, before)
	}
	same := aKey == bKey && aVal == bVal
	ok := same || aVal == want || (want == "" && fvNoLanguage(aVal))
	p.check("UILanguageKept", ok,
		"with %v, SanitizeEnvironment left %v, so the UI language changes from %q to %q", before, after, want, aVal)
}

// TestFVSanitizeEnvironment runs SanitizeEnvironment on every
// combination of fvLocaleValues across fvLocaleVars, then asks the real
// libc to load the resulting locale.
func TestFVSanitizeEnvironment(t *testing.T) {
	if setLocaleAll("xx_FV.INVALID") != "" {
		t.Skip("setlocale is the no-cgo stub, so libc can't be checked; build with CGO_ENABLED=1")
	}
	p := fvNewProps(t, []string{"LibcLoadsLocale", "UILanguageKept", "NoopWhenSupported"})
	saved := fvReadEnv()
	defer func() {
		fvSetEnv(saved)
		setLocaleAll("")
	}()

	var supported, unsupported []string
	for _, v := range fvLocaleValues[1:] {
		if libcSupports(v) {
			supported = append(supported, v)
		} else {
			unsupported = append(unsupported, v)
		}
	}
	// pt-BR and de_DE.UTF-8@euro are not in fvLocaleValues. pt-BR is a
	// hyphenated tag. de_DE.UTF-8@euro has both a codeset and a modifier.
	extra := []fvEnv{
		{"LANG": "pt-BR"},
		{"LC_ALL": "de_DE.UTF-8@euro"},
	}
	for _, before := range extra {
		if _, val := fvPref(before); !libcSupports(val) {
			unsupported = append(unsupported, val)
		}
	}
	if len(unsupported) == 0 {
		t.Skip("every test locale is generated on this system, so there is nothing to sanitize")
	}
	for _, before := range extra {
		fvSetEnv(before)
		SanitizeEnvironment()
		fvCheckLanguage(t, p, before, fvReadEnv())
	}

	runs := 0
	idx := make([]int, len(fvLocaleVars))
	for {
		before := fvEnv{}
		for i, k := range fvLocaleVars {
			before[k] = fvLocaleValues[idx[i]]
		}
		runs++
		fvSetEnv(before)
		SanitizeEnvironment()
		after := fvReadEnv()

		loaded := setLocaleAll("")
		p.check("LibcLoadsLocale", loaded != "",
			"with %v, SanitizeEnvironment left %v, and setlocale(LC_ALL, \"\") still fails, so glibc warns and GTK can hang at startup", before, after)

		fvCheckLanguage(t, p, before, after)

		allOK := true
		for _, k := range []string{"LC_ALL", "LC_MESSAGES", "LC_CTYPE", "LANG"} {
			allOK = allOK && libcSupports(before[k])
		}
		if allOK {
			same := true
			for _, k := range fvLocaleVars {
				same = same && before[k] == after[k]
			}
			p.check("NoopWhenSupported", same,
				"with %v, every locale is generated, but SanitizeEnvironment changed the environment to %v", before, after)
		}

		i := 0
		for ; i < len(idx); i++ {
			idx[i]++
			if idx[i] < len(fvLocaleValues) {
				break
			}
			idx[i] = 0
		}
		if i == len(idx) {
			break
		}
	}
	fmt.Printf("explored %d environments: %d values for each of %v; generated here: %q, not generated: %q\n", runs, len(fvLocaleValues), fvLocaleVars, supported, unsupported)
	p.report()
}
