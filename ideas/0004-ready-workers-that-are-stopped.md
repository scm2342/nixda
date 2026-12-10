# IDEA-0004: Ready workers that are stopped, not terminated

- Status: New
- Date: 2026-12-10
- Related ADRs: ADR-0009 (conflicts: workers are disposable)

## Idea

Keep some stopped workers (EBS only, no instance cost) with a filled store. A start from "stopped" is faster than a
new instance, and the store has the inputs of earlier builds.

## Reason

A shorter start time and fewer downloads.

## Notes

Spot instances can stop only with a persistent request. A stopped worker keeps state from earlier builds.
