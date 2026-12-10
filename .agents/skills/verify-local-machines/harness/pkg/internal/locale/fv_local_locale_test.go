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

// fvUILanguage is the language the user asked for: gettext's order of
// LANGUAGE, LC_ALL, LC_MESSAGES, LANG, with the codeset and modifier
// dropped. A C locale asks for none.
func fvUILanguage(e fvEnv) string {
	for _, k := range []string{"LANGUAGE", "LC_ALL", "LC_MESSAGES", "LANG"} {
		if v := strings.TrimSpace(e[k]); v != "" {
			return languageFromLocale(strings.SplitN(v, ":", 2)[0])
		}
	}
	return ""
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
	if len(unsupported) == 0 {
		t.Skip("every test locale is generated on this system, so there is nothing to sanitize")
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

		want, got := fvUILanguage(before), fvUILanguage(after)
		p.check("UILanguageKept", got == want,
			"with %v, SanitizeEnvironment left %v, so the UI language changes from %q to %q", before, after, want, got)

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
