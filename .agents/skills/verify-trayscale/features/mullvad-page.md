# Mullvad exit nodes

When this machine has the Mullvad capability, Trayscale adds a Mullvad Exit Nodes page under Exit Nodes in the sidebar. It groups Mullvad exit nodes into country expanders, switches to a flat list while searching locations, shows No matching exit nodes when nothing matches, and updates the sidebar label and active country subtitle when a Mullvad exit node is in use.

## Sub-features

- `mullvad-open` opens the Mullvad Exit Nodes page from the sidebar or from the self page `Exit node` row when a Mullvad node is active.
- `mullvad-grouped` lists Mullvad exit nodes grouped under country expander rows (`<flag> <country>`) when the search entry is empty.
- `mullvad-search` replaces the grouped expanders with a flat list of matching `switch '<flag> <city>, <country>'` rows while typing in the search entry.
- `mullvad-empty` hides the list and shows `No matching exit nodes` when no Mullvad exit node matches the query.
- `mullvad-toggle` turns a Mullvad exit node on or off from its switch row.
- `mullvad-active-chrome` changes the sidebar row label from `Mullvad Exit Nodes` to `<flag> <city>, <country>` and marks the active country expander with the subtitle `Current exit node location`.

## How to get to it (user POV)

- Choose `Mullvad Exit Nodes` (or the active `<flag> <city>, <country>` label) under `Exit Nodes` in the sidebar.
- Activate the `Exit node` row on the self page while a Mullvad exit node is in use (see [Exit node](./exit-node.md)).

## Driving it with control-trayscale

Preconditions:

- `control-trayscale doctor` reports `frame 'Trayscale'` and `gsettings_backend` equal to `memory`.
- Tailscale is connected and this machine has the Mullvad capability with at least one Mullvad exit node. `drive-trayscale`'s tsharness provides this with `-mullvad N` (for example `-mullvad 6`).
- Before toggling any Mullvad switch or `use_exit_node`, `check-fake-tailnet` must report `FAKE`. Never toggle Mullvad exit nodes against the user's real tailnet.
- AT-SPI `select` highlights the sidebar row without changing the content page. Opening the page directly from the sidebar needs a pointer click on `label 'Mullvad Exit Nodes'` (for example with `xdotool` on X11), or open it from the self page `Exit node` row while a Mullvad node is active.

- **Open and grouped list.** Click `label 'Mullvad Exit Nodes'` in the sidebar and snapshot `.agents/skills/verify-trayscale/artifacts/mullvad-page/grouped.tree.txt`. The visible page contains `grouping 'Mullvad Exit Nodes'`, an empty search `entry ''`, and country expander rows (`list item '<flag> <country>'`, for example `list item '🇸🇪 Sweden'`).
- **Search match.** With peer search closed so the Mullvad search bar is the only `entry`, run `control-trayscale fill --role entry --value "Stockholm"`, then snapshot `.agents/skills/verify-trayscale/artifacts/mullvad-page/search-match.tree.txt`. The country expanders are replaced by flat switch rows such as `switch '🇸🇪 Stockholm, Sweden'` with the server hostname label beneath it.
- **Toggle node.** Against tsharness (`FAKE`), run `control-trayscale click --role switch --name "🇸🇪 Stockholm, Sweden" --exact --index 1`, then snapshot `.agents/skills/verify-trayscale/artifacts/mullvad-page/search-checked.tree.txt` and check `tailscale debug prefs`. `ExitNodeID` names that Mullvad node, the switch shows `states=checked`, and the sidebar label changes from `Mullvad Exit Nodes` to `🇸🇪 Stockholm, Sweden`.
- **Empty search.** Run `control-trayscale fill --role entry --value "zzznomatch"`, then snapshot `.agents/skills/verify-trayscale/artifacts/mullvad-page/search-empty.tree.txt`. It contains `label 'No matching exit nodes'` and no location list.
- **Active country subtitle.** Clear the search with `control-trayscale fill --role entry --value ""` and snapshot `.agents/skills/verify-trayscale/artifacts/mullvad-page/active-country.tree.txt`. The grouped country expanders return, and `list item '🇸🇪 Sweden'` includes `label 'Current exit node location'`.
- **Clear exit node.** Run `control-trayscale action use_exit_node --i-mean-it` and snapshot `.agents/skills/verify-trayscale/artifacts/mullvad-page/cleared.tree.txt`. The sidebar label returns to `Mullvad Exit Nodes` and `Current exit node location` disappears.
- **Proof.** Keep the snapshots above along with `tailscale debug prefs` when toggling a node. Each snapshot must include `frame 'Trayscale'` and `grouping 'Mullvad Exit Nodes'`.

## Gotchas

- The Mullvad page is omitted from peer search results (`Ctrl+F` / `Search peers`). Keep peer search closed while driving Mullvad's own search `entry ''` so `--role entry` addresses the Mullvad search box unambiguously.
- Each Mullvad node row is an `AdwSwitchRow` and exposes two `switch` accessibles: index 0 is the row container (no AT-SPI actions) and index 1 is the inner `GtkSwitch`. Pass `--index 1` to `control-trayscale click`.
- Node row titles are the city name (`Stockholm`) while grouped under a country expander, and `<flag> <city>, <country>` (`🇸🇪 Stockholm, Sweden`) while searching in flat mode.
- The page menu button in the content header is insensitive on the Mullvad page (Mullvad has no page actions).
- Revealing an active Mullvad node from the self page `Exit node` row clears any active Mullvad search, expands the country, and focuses the node row after a 300 ms animation delay (covered in [Exit node](./exit-node.md)).
