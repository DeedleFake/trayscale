# Main window

The main window is titled Trayscale. When Tailscale is connected it shows a sidebar of this machine, exit nodes, online peers, and offline peers, and the main menu can hide offline peers. When Tailscale is not connected it shows a Not Connected page instead of that sidebar.

## Sub-features

- `window-title` shows a frame named `Trayscale`.
- `sidebar-sections` shows `This machine`, `Exit Nodes`, `Online`, and `Offline` while connected. A section with no peers has no title.
- `offline-toggle` hides and shows the `Offline` section from Show Offline Peers in the main menu.
- `offline-chrome` shows `Not Connected` when Tailscale is down. When Tailscale is logged out it also shows `Login Required`.
- `profile-private` shows `profile@example.com` in the profile dropdown when one profile exists under `TRAYSCALE_PRIVATE=1`, and `profile-1@example.com`, `profile-2@example.com`, ... when multiple profiles exist.

## How to get to it (user POV)

- Start Trayscale without `--hide-window`.
- Choose Show on the tray menu (not available on the isolated bus).
- Activate the already-running application so the window presents.
- For `offline-toggle`, choose Show Offline Peers in the primary window menu, or activate the `show-offline-peers` application action that menu item calls.

## Driving it with control-trayscale

Preconditions:

- `control-trayscale doctor` reports `frame 'Trayscale'` and `gsettings_backend` equal to `memory`.
- For `sidebar-sections`, `offline-toggle`, and `profile-private`, `tailscaled` is running and the node is connected. Each section title needs at least one peer in it: `Exit Nodes` needs a peer that offers an exit node (or Mullvad), `Online` an online peer, and `Offline` an offline non-exit peer. The offline-exit check needs a peer that is both offline and an exit node. `drive-trayscale`'s tsharness provides `echo-down` for that.
- For `offline-chrome`, Tailscale is not connected. Do not toggle the header switch to force that state.

- **Window.** The frame exists after launch. Run `control-trayscale find --role window --name Trayscale --exact`. Output is `frame 'Trayscale'`.
- **Connected sidebar.** Capture the tree. Run `control-trayscale snapshot --path .agents/skills/verify-trayscale/artifacts/main-window/connected.tree.txt`. The file contains `label 'This machine'`, plus `label 'Exit Nodes'`, `label 'Online'`, and `label 'Offline'` for each section that has peers.
- **Private profile.** In that same snapshot, `combo box 'profile@example.com'` is present with one profile, or `combo box 'profile-<N>@example.com'` when multiple profiles exist.
- **Offline toggle.** Hide offline peers. Run `control-trayscale action show-offline-peers`, then snapshot `.agents/skills/verify-trayscale/artifacts/main-window/offline-hidden.tree.txt`. It has no `label 'Offline'` and no non-exit offline peer labels. An offline exit node stays under `Exit Nodes`. Run the action again. The next snapshot has `label 'Offline'` back.
- **Offline chrome.** Only when Tailscale is already down. The snapshot contains `label 'Not Connected'` and `label 'Tailscale is not connected'` and does not contain `label 'This machine'`. When the node is still logged in, the profile combo still shows `profile@example.com` (or `profile-<N>@example.com` with multiple profiles) under `TRAYSCALE_PRIVATE=1`. When Tailscale is logged out, the snapshot also contains `grouping 'Login Required'`, `label 'Tailscale must be authenticated before it can connect.'`, and `button 'Open Browser to Login'`. Do not click that button. The combo is then `combo box ''` with `label '(None)'` inside it, not `combo box '(None)'`.
- **Proof.** Keep the snapshot. The frame name `Trayscale` and the section labels (or `Not Connected`) are the end state.

## Gotchas

- The unnamed header `switch` with `states=checked` is the Tailscale connect control. Do not click it.
- Isolated launch has no tray. Do not treat a missing tray icon as a product failure.
- A user-owned `trayscale --hide-window` can sit on the session bus at the same time. Doctor the isolated run, not that process.
- Offline peers disappear from the sidebar if `show-offline-peers` is off. Launch uses in-memory defaults, so the key starts on. `action show-offline-peers` flips it; run it an even number of times so later recipes see offline peers.
- While a search query is active the sidebar has no section titles. Close search before you check `sidebar-sections`.
- During a profile switch the window keeps the old profile's peers, its content is insensitive, and a spinner with the tooltip `Switching accounts` shows next to the profile drop-down until tailscaled reports `Running`, or for at most 5 seconds. `use_exit_node` and `search-peers` (`<Ctrl>f`) are disabled, and the `Search peers` toggle and search bar are insensitive. The main menu button stays sensitive. A snapshot taken then shows insensitive controls and no `Not Connected`. Wait for the spinner to go before you check anything else.
- The profile list is refreshed when the window is presented, when it becomes focused, and when the profile dropdown opens. tailscaled does not notify when another client deletes a non-current profile, so a stale list is possible until one of those happens.
