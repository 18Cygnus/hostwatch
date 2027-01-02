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
- `answers` are in the order they were asked. `operation` is the `operationId` in `spec/openapi.yaml`, or `null` for a path the contract does not have. `body` is JSON, a string for other content, or `null`. `type` is the `Content-Type`.
- A signed-in, reachable hub also always has `getMe`, `getHubStatus`, `getHubSettings`, `listHosts`, `listEvents`, `listIncidents`, `getIncidentCounts`, `listChecks`, `listSilences` and `listMaintenanceWindows` in every phase, whether the web asked or not.
- `events` are the frames of `getStream` in this phase, `hello` included. `getStream` has no entry in `answers`.

## How to answer a request

Take the answers of the current phase with the same `method`, `path` and `query`, in order, and repeat the last one. With none, look in earlier phases, newest first.

## Rows

`rows` is what the web itself made from these answers at `time`: `HOSTS` (`hostRow` in `adapters.js`), `RECENT` (`eventRow`) and `INC` (`incidentRow` in `30-incidents-hub.js`). It is `null` when the web shows a page without an account.
