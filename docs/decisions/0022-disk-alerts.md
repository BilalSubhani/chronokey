# 0022. Disk alerts: warn, then pause recording before the disk is full

- Status: Accepted
- Date: 2026-12-13

## Context

Chronokey usually runs next to other services. If history fills the
disk, the database, the logs and everything else on that machine fail
with it. Retention (0021) bounds history by time, not by size, so a
traffic spike can still fill the disk before the next sweep.

## Decision

A monitor checks every minute: how full the filesystem holding the data
directory is (computed like `df`), and how large the store is (Pebble's
own count).

- `-disk-warn 85` (percent): warn in the log, in `GET /api/status` and
  in a banner in the UI.
- `-disk-stop 95` (percent), or `-max-store 50GiB` if set: **pause
  recording**. Chronokey keeps forwarding every write to the shadow (so
  values stay exact) but stores nothing. The first skipped unit gets an
  Unknown barrier ("recording paused"), so no rebuild crosses the gap,
  and every key gets a fresh checkpoint on its first change after.
- Recording resumes on its own once usage is 2 points below the limit
  (98% of `-max-store`), so it doesn't flap. The retention sweep keeps
  running while paused, which is usually what frees the space.

## Alternatives considered

- **Keep recording until writes fail**: takes the rest of the machine
  down too, and Pebble handles a full disk badly.
- **Stop Chronokey entirely**: the shadow would fall behind and need a
  full resync later; pausing storage keeps everything else running.
- **Delete the oldest history to make room**: silently shortens the
  retention users chose. Better to say so and let them decide.
- **Prometheus metrics only**: planned for later, but a self-hosted tool
  must also say it in its own UI, where people actually look.

## Consequences

- A gap in history is visible (the barrier) instead of a crash.
- Thresholds are percentages of the whole filesystem: on a shared disk,
  other services' growth can pause recording too, which is the point.
