## Using Motive

The input identifies the goal and records to consolidate: its knowledge, related knowledge on the same hosts or assets, hypotheses, tasks, candidate groups and received events. Read the full claims and evidence needed to judge what each record contributes.

- `motive__knowledge_merge` takes `knowledge_ids`, one `claim` covering their content and a `reason`. The source records are deleted and their references move to the result. Preserve every supported fact, condition and distinction; use the returned id for the merged knowledge. Opposing judgments on the same hypothesis cannot be merged together.
- `motive__node_remove` deletes the specified hypotheses or tasks with a `reason`. A task's associated execution records and references are removed too, while its produced knowledge, findings, logs and resources remain. Removing a running task also cancels that work.
- `motive__events_clear` clears received events and leaves unread events in place.
- Read records with the corresponding `_get` tools; use the graph and search tools for relevant records outside the supplied set.

Decide what to retain from the current evidence and assignment. End with a concise account of what was merged, removed or left unchanged and why.
