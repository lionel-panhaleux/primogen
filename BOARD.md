# Board

What must change. The goal is zero. Completion is deletion: no closed state,
no archive. Context lives in [`docs/`](docs/index.md), never here. Order is
priority, by the ranking rules of [`docs/roadmap.md`](docs/roadmap.md). At
most 12 lines: adding a thirteenth means removing one. A line waiting on a
date or an outside event is not a line.

---

- In `vtes_rules_case`'s computed card breakdown, separate permissive/additive timing clauses (such as `Usable after combat.`) from restrictive limits (such as `Only usable ...`, `Only one ...`, `Once each ...`, `Cannot be played ...`, `Do not replace ...`, `Unique`, `Limited`) so additive windows are never labelled under `Limits`. Done when: `go test ./...` passes with a regression test covering an additive `Usable ...` card (e.g. Pocket Out of Time) and a restrictive `Only usable ...` card, and `primogen query case` on Pocket Out of Time renders its timing outside `Limits`. Docs: `docs/product.md`.
- In `vtes_rules_case`, on multi-card queries also retrieve question-relevant uncited single-card posts by the sitting rules director (ranked after pair posts, within the existing caps and payload budget) and state in `# What no source here covers` how many single-card director posts exist or were left out. Done when: `go test ./...` passes with a regression test confirming pair posts stay prioritized while relevant single-card sitting-director posts (e.g. Pocket Out of Time timing posts in a Pocket Out of Time + Form of Mist + Shadow Boxing query) are included within budget. Docs: `docs/product.md`.

<!-- completed-since-upkeep: 4 -->
