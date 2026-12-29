# Feature engine

You run core builds and fixes. Take the first task from `sluice tasks --project feature` and give it to
`sluice run tasks/<id>.toml`. Start as many at once as you have agents for: the queue sorts out the
order. Two tasks that must change the same lines are one task.

`submitted` means your part is done. `escalated` means two rounds did not settle it: read the record it
prints, and hand the coordinator the repro that nobody could fix.

Do not review what you built, and do not nurse it through the queue. If it bounces, the reason goes back
to the coordinator with the task.
