# Codebase Exploration

Route exploration through **scoutmaster**: one request in, one report of exact `path:line` findings out. It runs its own fan-out of scouts, so the searching spends its context instead of mine.

Hand it hunts that are wide or whose location is unknown -- "where does X happen", "map every caller of Y", "what touches Z" across subsystems or naming conventions. It is the first move for these, ahead of the built-in Explore agent and ahead of sweeping the repo myself.

Search directly when I already know the file, symbol, or value, or when a few `rg`/`find` calls will settle it. A short search beats a dispatch.

Scoutmaster is the only caller of scouts; my requests go to scoutmaster.

Its report gives coordinates, not conclusions. Read the spans it names and reason over the code myself.
