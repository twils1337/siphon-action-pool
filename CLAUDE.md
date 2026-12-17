# Working in siphon-action-pool

## Keep the README in step

Whenever you change anything other than `README.md` that affects what the
README documents, update `README.md` in the same commit. That includes adding,
removing or renaming a template, a companion script or an action input, and
changing what a template does, how it is triggered or how it is set up.

Before committing, reread every README section that mentions what you changed
(the "Available actions" table, "How to use", "Action inputs") and make sure
each one still describes it correctly: not just its name, but its description
too. Do the same for comments in a template's header that describe it.

Keep the "Available actions" table sorted alphabetically by name.

## Branches

Name branches with a conventional prefix that matches the change, like the
commit messages: `feat/...`, `fix/...`, `ci/...`, `docs/...`, `refactor/...`,
`chore/...`. For example: `feat/build-status-channel`.
