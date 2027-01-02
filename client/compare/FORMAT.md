# State files

`make -C client states` writes one file per playground state to `client/target/states/<screen>.<id>.json`, for example `host.pickgone.json`. The files are not in git. Two runs write the same bytes.

```json
{
  "format": 1,
  "state": "host.pickgone",
  "label": "Chosen disk gone",
  "shows": { "source": "^(?!.*29%).*86%", "flags": "s" },
  "timezone": "Asia/Jakarta",
  "address": { "path": "/", "hash": "#/overview/hst_web-1" },
  "steps": [
    { "do": "wait", "selector": "#view" },
    { "do": "click", "selector": "[data-arg*=\"/WD\"]" },
    { "do": "type", "selector": "#g-email", "value": "ada@example.com" },
    { "do": "phase", "index": 1 }
  ],
  "phases": [
    {
      "time": "2027-01-02T08:30:00.000Z",
      "down": false,
      "cut": false,
      "answers": [
        {
          "operation": "listHosts",
          "method": "GET",
          "path": "/api/v1/hosts",
          "query": "?limit=200",
          "sent": null,
          "status": 200,
          "type": "application/json",
          "body": { "items": [], "next_cursor": null }
        }
      ],
      "events": [{ "id": "101", "event": "host.updated", "data": {} }],
      "rows": { "hosts": [], "events": [], "incidents": [] }
    }
  ]
}
```

## Phases

A phase is what the hub says between two changes. Phase 0 is the hub when the app opens. A step `{"do": "phase", "index": n}` means: the hub changed now, and phase `n` holds what it says from here on. The playground changed it in code, so there is nothing else to replay for that step.

- `time` is the clock of both the hub and the app. It does not move inside a phase.
- `down` is true when the hub cannot be reached. `cut` is true when the open stream ended at the start of the phase.
- `answers` are sorted by path and query. Answers to the same request keep the order they were asked in, and a repeat with the same answer is written once. `operation` is the `operationId` in `spec/openapi.yaml`; a path the contract does not have stops the recording. `body` is JSON, a string for other content, or `null`. `type` is the `Content-Type`.
- A signed-in, reachable hub also always has `getMe`, `getHubStatus`, `getHubSettings`, `listHosts`, `listEvents`, `listIncidents`, `getIncidentCounts`, `listChecks`, `listSilences` and `listMaintenanceWindows` in every phase, whether the web asked or not.
- `events` are the frames of `getStream` in this phase, `hello` included. `getStream` has no entry in `answers`.

## How to answer a request

Take the answers of the current phase with the same `method`, `path` and `query`, in order, and repeat the last one. With none, look in earlier phases, newest first.

## Rows

`rows` is what the web itself made from these answers at `time`: `HOSTS` (`hostRow` in `adapters.js`), `RECENT` (`eventRow`) and `INC` (`incidentRow` in `30-incidents-hub.js`). It is `null` when the web shows a page without an account.

# Pictures and the comparison

`make -C client refs STATES='host.*'` writes `client/target/refs/<state>@<width>-<theme>.png` and `.json`, dark and light, scale 1. Windows are 641 × 2400, 1024 × 2400 and 1440 × 900: the tall ones show what is under the fold, so the app draws the same size. `STATES` takes names and `*`, separated by spaces or commas. Without it, every state.

`hwc compare WEB_DIR APP_DIR` compares each `.json` in `WEB_DIR` with the file of the same name in `APP_DIR`, and the `.png` beside it. It prints a table, writes `APP_DIR/failed/<name>.png` (web, app, difference: red counts as wrong, orange is smoothing) for each picture that fails the pixel rule, and exits with 1 when anything differs. `--only pixels,text` checks only those rules. The limits are in `limits.toml`.

```json
{
  "width": 1024,
  "height": 768,
  "scale": 1,
  "lines": [{ "text": "Overview", "x": 300.0, "y": 20.0, "w": 58.0, "h": 17.0, "looks": [{ "color": "#111113ff", "weight": 600, "size": 13 }] }],
  "icons": [{ "x": 24.0, "y": 147.0, "w": 16.0, "h": 16.0 }],
  "boxes": [{ "key": "range:24h", "x": 590.0, "y": 181.0, "w": 47.0, "h": 28.0 }],
  "tree": [{ "role": "button", "name": "Pause", "state": "" }],
  "tabs": ["nav:overview", "nav:incidents"]
}
```

- Sizes are in CSS pixels. `lines` may be in parts; the comparison joins parts that stand side by side, and leaves out a part that is only `·`, which the web draws with CSS. Text that only a screen reader gets is not a line.
- `looks` is the style of the text. `color` holds the opacity in its last byte. `weight` is the weight that is drawn: Geist ends at 600 in the web, so a heading without its own weight is 600 there, not 700.
- `icons` are the places of icons up to 32 px. Only the web file needs them.
- `key` is `data-act`, then `:` and `data-arg` when there is one. A control without `data-act` is `#id`, or its tag and name. A second control with the same key gets ` 2`.
- `tree` is in reading order. `role` is the ARIA role, `state` is `checked`, `disabled`, `expanded`, `pressed` and `selected` as `name=value`, sorted, separated by spaces. The roles in `ignored_roles` are skipped.
- `tabs` is the keys in Tab order from the top of the page.
- An app file may instead hold Rune's tree dump as `elements`. `lines` then come from `text`, `inkBounds`, `color`, `layerOpacity` and `textStyle`, and `boxes` from `key`. `tree` and `tabs` are still needed for those two rules.

# What the pixel rule counts

Text is covered first. Then a picture fails in three ways:

- More than `differing_percent` of the pixels differ by more than `channel_levels`.
- More than `wrong_pixels` are wrong within 8 px of one of them. A pixel is wrong when both versions are flat there and differ by more than `flat_levels`, or when no pixel next to it in the other picture comes near it. Near is `shape_percent` of the contrast around it, so a line that falls between two pixels passes and a line that is gone does not.
- An icon differs by more than `icon_percent` of its contrast at the best of nine positions, one pixel apart. Icons that are drawn correctly in Rune reach 11.4%. About 7% of wrong icons look so much alike that they stay under 12%, so look at icons too.
