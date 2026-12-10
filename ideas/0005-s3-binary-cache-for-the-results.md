# IDEA-0005: An S3 binary cache for the results

- Status: New
- Date: 2026-12-10
- Related ADRs: ADR-0007 (the results are in the store of the coordinator)

## Idea

The workers or the coordinator also write the results to an S3 binary cache. Users and workers substitute from it.

## Reason

The cache stays when the coordinator goes away, and the coordinator needs less disk.

## Notes

Transfer cost of S3 to the internet. The signatures stay on the coordinator.
