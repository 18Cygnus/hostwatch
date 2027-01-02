# The rules of hw-state

## How the network layer drives it

`step(&mut state, event, clock)` is the only way in, and its effects are the only way out.

1. Give every event both clocks: one that never goes back, in milliseconds from any start, and the time of day.
2. After each step, call `step` with `Event::Tick` at `state.wake_at()`, which is a time on the first clock, or earlier when something happens.
3. `OpenStream` replaces the stream that is open. Hand over its bytes as they come, in `Event::Bytes` with its `conn`. Report its end, or an answer that is not `200`, once in `Event::StreamEnded`.
4. Answer `Read` and `Write` with their `id`. Turn a `304` into the answer it stands for. `Cancel` means that nobody waits any more. Never send a `Write` twice, also not after a lost connection.
5. `DropConnections` means that idle connections may be dead. Use new ones from now on, and let writes that are on their way end by themselves.
6. `Event::SignedIn` says that there is a session to use, `Event::SignedOut` that there is none. No effect ever asks to delete a session: a `SessionEnded` picture keeps its data and is checked again. Send `SignedOut` before you sign in to another hub or as somebody else: signing in alone keeps the counts of N1, and every open incident of the other hub would ring.
7. After `Changed`, read `state.picture()`. A picture that was handed out never changes, and a part that stayed the same keeps its address.
8. `Show(None)` means that no window is open. Notifications keep coming.
9. Send `Event::Woke` when the computer wakes up and when the network comes back, and `Event::Retry` when somebody presses Try again.
10. Only `Live` and `Polling` may look healthy, in the window and in the tray. `SessionEnded`, `HubTooOld`, `Offline` and `SignedOut` are the "not connected" shape.

## The rules

Each rule names the web line it was ported from. The lines are those of `web/static/js/api/` at `9e33f0f1`. "New" means that the web has no such rule, and "Changed" that it has another one.

The letter names the property in `tests/worlds` that random worlds keep:

- **A** 60 seconds after the network is healthy, the app equals the hub. After 20 connections within a minute it is 65, because of S12.
- **B** Never Live after 45 seconds without data.
- **C** No write is sent twice.
- **D** An old event never replaces newer data.
- **E** At most 20 stream connections in any minute.
- **F** No notification without a higher `notify_count`, or an incident that the hub told nobody for a minute. Each of these rings.
- **G** A jump of either clock never ends the session.
- **H** Never Live when a part that every page needs could not be read for more than 10 seconds.
- **I** An ended session is told exactly once.

## Time

| # | Rule | Web | Property |
|---|---|---|---|
| T1 | Time comes in as two clocks. Waits are counted on the one that never goes back | New, `Date.now()` in the web | G |
| T2 | When the two clocks disagree by more than 5 s between two steps, the computer slept or a clock was set. Every connection counts as dead: the app is Stale until everything was read again | Changed, `store.js:547` | A B G |
| T3 | A smaller disagreement is added to the waits, so many short sleeps do not stretch the 45 s | New | B |
| T3b | When the smaller ones add up to 5 s, the clock of the hub is read again | New | A |
| T4 | Times on screen use the clock of the hub. The difference comes from `hub/status.now`, less half of the way there and back, and from `hello` | Changed, `store.js:237` | A |

## The stream

| # | Rule | Web | Property |
|---|---|---|---|
| S1 | The stream is opened first. The full read waits for its greeting, at most 100 ms | `store.js:295-299` | A |
| S2 | A greeting means: read everything. A read that already runs starts again, except the first one, which ends and is then done once more | Changed, `store.js:404-413` | A |
| S3 | Events that arrive while a read runs are held, then applied in order after it | `store.js:204`, `246-248`, `414` | A D |
| S4 | An event whose id is not higher than the last applied one is ignored | `store.js:429` | D |
| S5 | After `resync` the numbering starts again. Held events are applied first, because the result of a check comes only as an event | `store.js:405` | A |
| S6 | Each connection sends the id of the last frame it saw | `stream.js:76`, `85` | A |
| S7 | 45 s without a byte ends the connection. A comment of the hub counts as life | `stream.js:69` | B |
| S8 | A connection that gives no byte for 10 s is given up | New | A |
| S9 | The pause before the next try is 1, 2, 4 up to 30 s, or what the hub asks for. The hub may ask for 60 s at most | Changed, `stream.js:54` | A E |
| S10 | The count of failures starts again only after a greeted connection lived 10 s | Changed, `stream.js:84` | E |
| S11 | `bye` opens the stream again at once. It does not end the session | `store.js:400-403` | G |
| S12 | The 21st connection of a minute waits | New | E |
| S13 | Bytes of a connection that was replaced are ignored | `stream.js:65`, `83` | D |
| S14 | A read that succeeds after one that failed opens the stream at once. A hub that starts answers `503` and asks for 5 s, and is live again with the first read | Changed, `store.js:567` | A |

## Reading

| # | Rule | Web | Property |
|---|---|---|---|
| R1 | One full read at a time. What is asked meanwhile is read after it | `store.js:252-264` | A D |
| R2 | A read lands when every part was answered. A part that failed keeps what it had and is asked again in 5 s, so one broken answer never hides an incident. Without an old value only what is muted may be missing. When the hub cannot be reached, the other parts are not waited for | Changed, `store.js:240-244`, `563` | A F H |
| R3 | Changes within 200 ms are read together | `store.js:267-273` | A |
| R4 | Each event names the parts it makes old | `store.js:24-29`, `435-449` | A |
| R5 | A list is read page by page to the end | `store.js:162-172` | A |
| R6 | While the stream is away for 3 s or more, everything is read every 5 s | `store.js:563` | A |
| R7 | Everything is read again after 30 minutes | `store.js:563` | A |
| R7b | `host.deleted` removes the server and reads the state of the hub and the events again | Changed, `store.js:438` | A |
| R8 | A change of the internet state of the hub reads hosts and events again | `store.js:235` | A |
| R9 | `host.updated` changes the status, the presence and the numbers of a known server in place. When it went silent or came back, the servers are read again for the times | Changed, `store.js:439-448` | A |
| R9b | `incident.changed` always reads the active incidents again, because a new `notify_count` comes as `updated` | Changed, `store.js:435` | A F |
| R10 | Numbers that the hub took back are taken back here too | Changed, `store.js:446` | A |
| R11 | `host.updated` with a sample up to 60 s older than the shown one came late and is dropped. An even older one means that the clock of that server was set back | New | D |
| R11b | Within 5 s after a greeting, which repeats missed events, or after the servers were read, only an update with a newer sample is trusted. For any other the servers are read again | New | D |
| R12 | An event that cannot be read makes the app read everything | New | A |
| R13 | Silences and maintenance windows belong to the full read, and are read every 15 s while a page is shown. Checks join when a window names a group | Changed, `store.js:174-191`, `557` | A |
| R14 | A read without an answer for 30 s failed | `client.js:54` | A |
| R15 | The newest result of each check is kept from `check.updated` | `store.js:432` | A |

## Who you are

| # | Rule | Web | Property |
|---|---|---|---|
| U1 | After a `401` the app asks `/me` before it believes that the session ended. When `/me` answers, the stream comes back with its usual pauses | `26-hub.js:97` | A G |
| U1b | A session that ended keeps the data on screen, marked as old. Nothing can be written | Changed, `store.js:453-464` | C |
| U1c | An ended session is asked for again every 5 minutes, and at once on sign-in, Try again, a window that opens, a wake-up or a network that comes back, because a hub with a wrong clock refuses a good session for a while. A hub that is too old is asked for in the same way | Changed, `store.js:533` | A G |
| U1d | Signing in starts from nothing, except for the counts of N1 | `store.js:513-518` | F |
| U2 | A hub older than 0.1.1 is not read further. `dev` counts as newest | New | |
| U3 | Another role forgets what other pages kept, and reads the page again | `store.js:231-234` | A |
| U4 | An answer that was asked before a sign-out is ignored | `store.js:207`, `221` | D |
| U5 | When the session ends there is one notification, because nothing is watched any more. It is withdrawn when the session lives again or somebody signs out | New | I |

## The state of the connection

| # | Rule | Web | Property |
|---|---|---|---|
| C1 | Live needs a greeted stream | `store.js:125` | B |
| C2 | A stream that is away for less than 3 s is not mentioned | `store.js:39-45` | |
| C3 | After 3 s it is Offline when the hub cannot be reached, otherwise Stale | `store.js:41`, `44` | B |
| C4 | After 60 s it is Polling when reads succeed, otherwise Offline | `store.js:43`, `124` | B |
| C5 | What every page needs counts as old when a read of it did not land whole for 10 s, and at once after a sleep or an ended session. The app is then Stale until it did, also when the stream is fine. A page that waits for its own data does not make it Stale | Changed, `store.js:123` | H |
| C5b | The time of the data moves only while nothing is missing | Changed, `store.js:394` | |
| C6 | 45 s without a byte makes it Stale at once, without the 3 s of C2 | Changed, `store.js:39-45` | B |

## Writing

| # | Rule | Web | Property |
|---|---|---|---|
| W1 | A write is sent once. Without an answer its outcome is unknown, and the app reads what is true | `store.js:497-502` | C |
| W2 | The same write is ignored while the first one is on its way | `30-incidents-hub.js:3` | C |
| W3 | A write is refused, and not kept for later, unless its own data is fresh: nothing newer is missing, and a stream keeps it or it was read within 15 s. Acknowledge and Mark resolved need the list of incidents, Reopen and a runbook step also the page of the incident, disk alerts the servers. Another part of the hub may be broken meanwhile | Changed, `14-5-state-resilience.js:53` | C |
| W4 | A read that was asked before the answer to a write is thrown away and asked again | `store.js:226-230`, `366-370` | A D |
| W5 | A write forgets what other pages kept | `store.js:156` | A |

## The page that is shown

| # | Rule | Web | Property |
|---|---|---|---|
| P1 | A page reads its own data when it opens, when it is old, when an event concerns it and after a greeting | `store.js:341-377`, `424`, `562` | A |
| P1b | A server page is read again when its server got another status, also when a read found that before the event did | Changed, `26-hub.js:26` | A |
| P2 | Pages passed within 200 ms of each other ask only for the first and the last | `store.js:389` | |
| P3 | Another view of the same server keeps the old data until the new data is there. Old data that becomes wanted again is read again | `store.js:383-386` | |
| P4 | A page seen before shows what it had while it reads again. 20 answers are kept | `store.js:332-339` | |
| P5 | A failed read is asked again in 5 s, and the page keeps what it had | `store.js:360-363`, `562` | A |
| P6 | A server page reads at most every 2 s because of events | `store.js:281` | |
| P7 | The open incidents without a filter come from the full read | `30-incidents-hub.js:43` | A |

## Notifications

| # | Rule | Web | Property |
|---|---|---|---|
| N1 | Notify when an incident is open and its `notify_count` is higher than the last one read, open or acknowledged | New | F |
| N2 | The first read after a sign-in only learns the counts | New | F |
| N3 | One notification per incident. A higher count replaces it | New | F |
| N4 | It is withdrawn once the incident is no longer open | New | F |
| N5 | An incident missing from a list that was cut off at 200, or that had a row that could not be read, may still be open, so nothing is withdrawn | New | |
| N6 | After 2 minutes without the hub, two or more become one summary. A summary names every open incident that one of them named | New | F |
| N7 | The app is a channel of its own. It also rings for an incident that is open for 60 s by the clock of the hub while its `notify_count` is 0, because a broken or missing channel never raises the count | New | F |
| N7b | That needs urgency `wake` or `today`, no acknowledgement, no mute and no maintenance window now. `today` waits for the end of the quiet hours | New | |
| N7c | It rings once for this reason. A count that then goes from 0 to 1 stays silent, and 2 rings as in N1. An incident that closed and opened again starts anew | New | F |
| N7d | Incidents that become due together are one summary | New | F |
| N7e | What was open at the first read, or opened while the computer slept for an hour or more, does not ring: the tray shows it. What opened while only the connection was away rings when the app is back | New | F |
| N7f | It only rings on data that was just read or that a live connection keeps, so an incident that closed meanwhile does not ring | New | F |

## Left out

- A hidden tab, the shared stream, `CROWDED_MS` and the page that reloads itself after an update are about browsers.
- Another user behind the same session (`store.js:208`) cannot happen: the app has one session, and a new one starts from nothing.
- Repainting every 10 s (`store.js:570`) belongs to the window that draws the ages.
- `ruleRow`, `channelKind`, `sendProblem` and `heartbeatProblem` of `adapters.js` come with the pages for rules and channels.
