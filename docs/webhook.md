# Webhook messages

A webhook channel with format `json` sends each message as one HTTP `POST` to your URL. The formats `discord` and `slack` send a chat message in the shape those services expect, not the JSON below.

- The body is JSON and `Content-Type` is `application/json`.
- `User-Agent` is `hostwatch/` followed by the hub's version.
- If the channel has a header name and value, the hub sends that header too.
- Answer with any `2xx` status. Any other status counts as a failure. The hub does not follow redirects.
- A queued message that fails is tried again after 10 seconds, 30 seconds, 2 minutes, 10 minutes and 30 minutes, or later when you send `Retry-After` in seconds, at most an hour. A `3xx` or `4xx` status other than `408` and `429` is not tried again. A message can arrive twice when the hub stops right after you answered.
- The hub waits at most 10 seconds. It does not read your answer's body.

## Fields

| Field | Meaning |
|---|---|
| `event` | Why the message was sent. See the list below. |
| `urgency` | `wake` or `today`: the urgency of the alert rule. A `resolved` message keeps it, so do not page anyone for it. A `test` message has `wake` when a rule that wakes you uses the channel. |
| `title` | One line, at most 120 characters. The title of a certificate alert can change while the alert is open, so do not match messages by it. Match them by the incident link: the `link` of the entry in `alerts`, or the message's `link` when the entry has none. A hub with no public URL sends neither. |
| `link` | A page of your hub. Left out when the hub has no public URL. |
| `note` | A sentence about the whole message, left out otherwise. It reads `All checks are failing. The hub's own connection may be down.` when a `firing` message holds three or more failing checks and no active check passed its last cycle. |
| `alerts` | The alerts in this message. Left out when there are none. |

Each entry of `alerts` has a `title` and may have the fields below. Its `title`, `host`, `value` and `threshold` are one line of at most 120 characters each. All alerts are in the JSON; only the chat formats leave some out, and say how many, when a message is too long for the service.

| Field | Meaning |
|---|---|
| `host` | The host the alert is about. |
| `detail` | For a failing check: what was checked (host and port only) and why it failed; a `firing` alert also says how many checks in a row. Not on a `resolved` message. |
| `value`, `threshold` | What was measured, and the limit of the rule. Both are text. Not on a `resolved` message. For a certificate they are in the `firing` message only, because the number of days goes stale. |
| `duration_seconds` | How long the alert has lasted, or lasted before it recovered. A `firing` alert has none. |
| `recovered` | `true` when the alert is over because the problem ended. |
| `closed` | `true` when the alert was closed without that: its disk has not been reported for 24 hours. `detail` says so, and the chat formats title the message `Closed:`. |
| `link` | The incident page. |
| `runbook` | The runbook of the rule, as written, with line breaks. |

A field that has no value is left out. New fields and new events may be added later, so ignore what you do not know.

## Events

Queued messages of one urgency arrive in the order they are due. An alert with `urgency` `wake` goes ahead of everything else on its channel, and a message that waits for another try holds back only its own urgency. A recovery goes with `today` here.

One channel gets at most 30 queued messages a minute. The rest then arrive as one message for each urgency, `wake` first, whose `title` is like `70 more alerts, open the dashboard` and whose `alerts` are the ones it stands for. Its `event` is `firing`, or `resolved` when every one of them is a recovery.

### `firing`

An alert started.

```json
{
  "event": "firing",
  "urgency": "wake",
  "title": "Database disk at 91% and rising",
  "link": "https://hw.example.org/#/incidents/inc_01JXEXAMPLE",
  "alerts": [
    {
      "title": "Database disk at 91% and rising",
      "host": "db-primary",
      "value": "91%",
      "threshold": "90%",
      "link": "https://hw.example.org/#/incidents/inc_01JXEXAMPLE",
      "runbook": "- Remove old archives\n- Grow the volume"
    }
  ]
}
```

### `repeat`

The alert is still firing and nobody has acknowledged it.

```json
{
  "event": "repeat",
  "urgency": "wake",
  "title": "web-1 stopped reporting",
  "link": "https://hw.example.org/#/incidents/inc_01JXEXAMPLE",
  "alerts": [
    {
      "title": "web-1 stopped reporting",
      "host": "web-1",
      "duration_seconds": 14400
    }
  ]
}
```

### `resolved`

The alert is over. An entry with `closed` in place of `recovered` did not recover.

```json
{
  "event": "resolved",
  "urgency": "wake",
  "title": "web-1 stopped reporting",
  "link": "https://hw.example.org/#/incidents/inc_01JXEXAMPLE",
  "alerts": [
    {
      "title": "web-1 stopped reporting",
      "host": "web-1",
      "duration_seconds": 900,
      "recovered": true
    }
  ]
}
```

### `mute_expired`

A mute ended and the alert is still firing.

```json
{
  "event": "mute_expired",
  "urgency": "today",
  "title": "shop certificate expires 5 Jan",
  "link": "https://hw.example.org/#/incidents/inc_01JXEXAMPLE",
  "alerts": [
    {
      "title": "shop certificate expires 5 Jan",
      "duration_seconds": 3600
    }
  ]
}
```

### `digest`

Several alerts in one message, for example those held back during quiet hours. Some may already be over.

```json
{
  "event": "digest",
  "urgency": "today",
  "title": "2 alerts overnight",
  "link": "https://hw.example.org/#/incidents",
  "alerts": [
    {
      "title": "Disk almost full on db-primary",
      "host": "db-primary",
      "duration_seconds": 600,
      "recovered": true
    },
    {
      "title": "Backup is 40 hours old",
      "duration_seconds": 14400
    }
  ]
}
```

### `test`

An admin pressed Send test.

```json
{
  "event": "test",
  "urgency": "today",
  "title": "hostwatch test: ops",
  "link": "https://hw.example.org"
}
```
