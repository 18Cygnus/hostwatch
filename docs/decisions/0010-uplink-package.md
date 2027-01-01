# 0010 A package for the internet connection of the hub

Status: accepted.

## Context

Before an outside check or server is reported as down, the hub has to know whether it still has internet itself. That needs state (which addresses answered, since when the hub is cut off) that both the check scheduler and the alert engine read. `netguard` is stateless and knows no database, and domain packages do not import each other.

## Decision

A domain package, `internal/uplink`. It dials through `netguard`, keeps its state in `metrics_meta`, and is handed to `check`, `alert` and `notify` as plain functions in `internal/hub`.

One rule decides: the hub has no internet when two machines outside that answered until now fall silent together and nothing outside answers. An address that stays silent while something else answers is dead, and counts no longer. Earlier versions had one exception per case found in review, and each one hid or raised alerts in another case. `TestFR_HUB_05_ARY110_RandomHomes` plays random homes whose truth is known, and holds the rule to it.

The DNS of the hub counts as one more machine outside. The line is asked through addresses only, and a name through a lookup only. When no name of two or more domains can be looked up, what needs a name waits and the rest is judged, as long as one address answers; when the last machine is silent as well, two things are, and the line is cut. The two states are kept apart, each with its own record in `metrics_meta`. Names are looked up beside the 10 second beat, because a silent resolver takes 10 seconds to give up. `TestFR_HUB_05_ARY152_RandomHomesWithoutNames` plays the same homes with a DNS that fails at once, falls silent or is slow, through the real guard, prober and resolver.

No new dependency. Binary size: no library is added.
