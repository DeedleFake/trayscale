package metadata

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestParseReleaseNotesIgnoresNonReleaseElements(t *testing.T) {
	xml := `<?xml version="1.0" encoding="UTF-8"?>
<component>
	<description><p>App description</p></description>
	<releases>
		<release version="v1.2.3">
			<url type="details">https://example.com/v1.2.3</url>
			<description><ul><li>Fixed bug</li></ul></description>
		</release>
	</releases>
</component>`

	ver, notes := parseReleaseNotes(strings.NewReader(xml))
	require.Equal(t, "v1.2.3", ver)
	require.Equal(t, "<ul><li>Fixed bug</li></ul>", notes)
}

func TestParseReleaseNotesWithoutReleaseDescription(t *testing.T) {
	xml := `<?xml version="1.0" encoding="UTF-8"?>
<component>
	<description><p>App description</p></description>
	<releases>
		<release version="v2.0.0">
			<url type="details">https://example.com/v2.0.0</url>
		</release>
		<release version="v1.0.0">
			<description><p>Older notes</p></description>
		</release>
	</releases>
</component>`

	ver, notes := parseReleaseNotes(strings.NewReader(xml))
	require.Equal(t, "v2.0.0", ver)
	require.Equal(t, "", notes)
}
