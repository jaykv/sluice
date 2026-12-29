package flow

// What agents are told. Kept short: rules a machine can check are checked, not requested.

const buildPrompt = `You are building one change in the project in the current directory.

Goal:
%s

Done when:
%s

Read .agents/skills/design-principles/SKILL.md and .agents/skills/project-goals/SKILL.md first.
If the way forward is not obvious, follow .agents/skills/empirical-research/SKILL.md.
Edit the files directly. Add tests that fail without your change. Change nothing the goal does
not need. Do not commit, and do not sign your work. Your working tree when you stop is the result.
`

const fixPrompt = `The project in the current directory holds your first attempt at one change. It was blocked.

Goal:
%s

Done when:
%s

What blocked it, each reproduced by running it:
%s

Fix the causes, not the symptoms, and turn each repro into a test. Edit the files directly. Do
not commit, and do not sign your work. This is the last round.
`

const reviewPrompt = `Review %s: separate attempts at the same change. Each folder is a full copy of the project
with that attempt applied, and the .diff beside it shows what it changed.

Goal:
%s

Done when:
%s

Follow X/.agents/skills/code-review/SKILL.md if it is there. Run the code. You may edit these
copies freely; nobody else sees them.

Report a finding only if you can prove it. A repro is a set of files to add to a clean copy of
the project and a command to run from its root. It must exit 1 when the bug is there and 0 when
it is not. It will be run, and a finding whose repro does not fail is dropped.

End your reply with one JSON object of this shape. Use an empty list for an attempt with no
findings. "prefer" is the attempt you would land, or null. "run" is a command and its arguments.
%s
`
