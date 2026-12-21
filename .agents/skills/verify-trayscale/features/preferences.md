# Preferences

Preferences is a dialog with a General group (tray icon and exit node selection) and a Taildrop group (auto-save received files).

## Sub-features

- `prefs-open` opens the Preferences dialog from the app menu action.
- `prefs-general` shows a `General` group with `switch 'Use Tray Icon'` and the `Exit Node` combo row. See [Exit node](./exit-node.md) for what `Exit Node` does.
- `prefs-taildrop` shows a `Taildrop` group, including `Auto-save Received Files` and a `Choose folder` suffix button that is sensitive only while auto-save is on.

## How to get to it (user POV)

- Choose Preferences in the primary window menu.
- Activate the `preferences` application action (what that menu item calls).

## Driving it with control-trayscale

Preconditions:

- `control-trayscale doctor` reports `frame 'Trayscale'`.
- Launch compiled the schema into the run dir so the dialog can bind GSettings. If settings were missing, the app would toast `Settings schema not found` instead of opening the dialog.

- **Menu action.** Open Preferences. Run `control-trayscale action preferences`. Exit is 0.
- **Dialog.** Wait for the dialog. Run `control-trayscale wait --role dialog --name Preferences --exact --timeout 10`. Output is `dialog 'Preferences'`.
- **Groups.** Capture the tree. Run `control-trayscale snapshot --path .agents/skills/verify-trayscale/artifacts/preferences/open.tree.txt`. Under `dialog 'Preferences'` the tree contains `grouping 'General'` (with `switch 'Use Tray Icon'` and `combo box 'Exit Node'`) and `grouping 'Taildrop'`. The Taildrop group has `switch 'Auto-save Received Files'`, a `No folder selected` subtitle until a folder is chosen, and `button 'Choose folder'`. The button is visible while auto-save is off but is sensitive only while auto-save is on. Do not click it in a routine proof; it opens a folder chooser. AT-SPI snapshots do not record sensitive or insensitive.
- **Proof.** Keep `open.tree.txt`. It must contain `frame 'Trayscale'`, `dialog 'Preferences'`, `grouping 'General'`, and `grouping 'Taildrop'`.

## Gotchas

- Each `AdwSwitchRow` (`Use Tray Icon`, `Auto-save Received Files`) exposes two `switch` accessibles: index 0 is the row container (no AT-SPI actions) and index 1 is the inner `GtkSwitch`. Depth-limited snapshots (`--max-depth 25`) cut off Preferences rows; use the default `--max-depth 60`.
- Launch uses `GSETTINGS_BACKEND=memory`. Preference changes in this instance do not write the user dconf database. Still avoid toggling tray or auto-save unless the feature under test is that binding.
- Enabling Auto-save Received Files with an empty folder opens a file chooser. Do not turn that switch on in a routine proof.
- The isolated bus has no tray watcher. A tray-icon switch does not place an icon on the user panel.
