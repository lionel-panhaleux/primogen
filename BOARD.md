# Board

What must change. The goal is zero. Completion is deletion: no closed state,
no archive. Context lives in [`docs/`](docs/index.md), never here. Order is
priority, by the ranking rules of [`docs/roadmap.md`](docs/roadmap.md). At
most 12 lines: adding a thirteenth means removing one. A line waiting on a
date or an outside event is not a line.

---

- In `vtes_rules_case`, on multi-card queries also retrieve question-relevant uncited single-card posts by the sitting rules director (ranked after pair posts, within the existing caps and payload budget) and state in `# What no source here covers` how many single-card director posts exist or were left out. Done when: `go test ./...` passes with a regression test confirming pair posts stay prioritized while relevant single-card sitting-director posts (e.g. Pocket Out of Time timing posts in a Pocket Out of Time + Form of Mist + Shadow Boxing query) are included within budget. Docs: `docs/product.md`.

<!-- completed-since-upkeep: 5 -->
