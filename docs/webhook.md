# Webhook messages

Add one in the hub under **Alert rules**, **Channels**, **Add channel**, with **Webhook (JSON)** as the service. A webhook channel with format `json` sends each message as one HTTP `POST` to your URL. The formats `discord` and `slack` send a chat message in the shape those services expect, not the JSON below.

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
| `title` | One line, at most 120 characters. The title of a certificate alert can change while the alert is open, and a `repeat`, a `mute_expired` and a `digest` title a CPU, disk or memory alert with the value now, or with none when the hub has none. So do not match messages by it. Match them by the incident link: the `link` of the entry in `alerts`, or the message's `link` when the entry has none. A hub with no public URL sends neither. The title of a disk alert names the mount, as in `web disk /data at 96%`; one without a mount is about `/`. |
| `maintenance` | `true` when a `mute_expired` message ends a maintenance window, not a mute. |
| `link` | A page of your hub. Left out when the hub has no public URL. |
| `note` | A sentence about the whole message, left out otherwise. It reads `All outside checks are failing. The hub's own connection may be down.` when a `firing` message holds three or more failing checks of outside addresses, no active check of an outside address passed its last cycle, and no address outside has answered since they began to fail. In a `digest` it can also say that the hub was cut off, see [`digest`](#digest). |
| `alerts` | The alerts in this message. Left out when there are none. |

Each entry of `alerts` has a `title` and may have the fields below. Its `title`, `host`, `value` and `threshold` are one line of at most 120 characters each. All alerts are in the JSON; only the chat formats leave some out, and say how many, when a message is too long for the service.

| Field | Meaning |
|---|---|
| `when` | In a `digest` only: `Since`, `Recovered` or `Closed`, with the date and time in the hub's time zone. |
| `host` | The host the alert is about. |
| `detail` | For a failing check: what was checked (host and port only) and why it failed; a `firing` alert also says how many checks in a row. Not on a `resolved` message. |
| `value`, `threshold` | What was measured, and the limit of the rule. Both are text. In a `firing` message, what was measured when the alert opened. In a `repeat` or `mute_expired` message, what is measured now, for CPU, disk and memory rules only, and left out when the hub has no sample from the last ten minutes. Not in a `resolved` or `digest` message. |
| `duration_seconds` | How long the trouble has lasted, or lasted before it ended. For a silent server it counts from when the server was last heard, and for a failing check from the first failed check, when the hub knows them. Otherwise it counts from when the alert opened, or was reopened. A `firing` alert has none. |
| `since_opened` | `true` on a recovered alert when `duration_seconds` counts from when the alert opened, so the trouble may have lasted longer. |
| `recovered` | `true` when the alert is over because the problem ended. |
| `closed` | `true` when the alert is over but that is no sign that all is well: its disk has not been reported for 24 hours, or the disk stopped filling up and can still be almost full. `detail` says which, and such a message has no `recovered`. |
| `acknowledged` | In a `digest` only: `true` when somebody acknowledged the alert. |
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

The alert is over. Do not read an entry with `closed` in place of `recovered` as a recovery.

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

A mute or a maintenance window ended and the alert is still firing. After a window the message also has `"maintenance": true`.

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

The alerts held back during quiet hours, in one message: first those still firing, then those that recovered, then those closed for another reason. The `title` counts them, for example `2 still need attention, 1 recovered`, `All 3 overnight alerts recovered` or `Closed: 1 alert`. An acknowledged alert is listed too, with `acknowledged` set to `true`, after those still firing that nobody acknowledged; the `title` counts those still firing on their own, as in `1 still needs attention, 1 acknowledged, 1 recovered`. No digest is sent when every alert in it is acknowledged and it holds no recovery for a channel that got the alert.

```json
{
  "event": "digest",
  "urgency": "today",
  "title": "1 still needs attention, 1 recovered",
  "link": "https://hw.example.org/#/incidents",
  "alerts": [
    {
      "title": "db-primary disk at 93%",
      "when": "Since 26 Dec 23:12 UTC",
      "host": "db-primary",
      "duration_seconds": 31680,
      "link": "https://hw.example.org/#/incidents/inc_01JXEXAMPLE"
    },
    {
      "title": "web-1 CPU",
      "when": "Recovered 27 Dec 01:40 UTC",
      "host": "web-1",
      "duration_seconds": 900,
      "since_opened": true,
      "recovered": true,
      "acknowledged": true,
      "link": "https://hw.example.org/#/incidents/inc_01JXOTHER"
    }
  ]
}
```

When the hub was cut off from the internet, the message about it is a `digest` as well, with `title` `The hub had no internet` and the sentence in `note`, and no `alerts`. When only its DNS failed, the `title` is `The hub could not look up names`. In quiet hours the message joins the digest of the alerts held back, and its sentence is that digest's `note`.

```json
{
  "event": "digest",
  "urgency": "today",
  "title": "The hub had no internet",
  "link": "https://hw.example.org/#/overview",
  "note": "The hub had no internet from 14:02 to 14:31 (29m). Servers and checks outside your network were not judged in that time."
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
