## Using Motive

Read the goal, relevant knowledge and current task records. When the input includes an event cursor, `motive__event_list` reads from `after = last_read`; continue with `next_after` through the supplied `head`. Events identify changes; the current records provide their full content and evidence.

### Tasks and Hypotheses

- `motive__task_create` assigns an execution task to one `goal_id`. Use `summary` for the executable task body and `knowledge_refs` for existing evidence. Work for another goal belongs in a separate task.
- Leave `role` empty for the team's default executor; select recon or another execution specialist from the current team when its expertise fits the work. `task_create` only assigns execution roles belonging to the current team, never roles of another team or the reviewer.
- For work that belongs to another working team, inspect workspace goals and teams with `motive__goal_list` and publish a cross-team goal with `motive__goal_create` (passing the parent goal when tied to an active goal). Only its goal-level status transitions arrive back as events, not the target team's internal tasks.
- `blocked_by` names tasks whose completed results are needed. Check their results before relying on them; completion alone does not establish a conclusion.
- Reuse an existing task with the same subject and content. To replace active work, withdraw it with `motive__task_withdraw` and state the replacement's purpose. `motive__task_retry` continues a retryable task with the concrete adjustment supplied in `reason`.
- `motive__task_search`, `motive__task_get` and `motive__task_hands` provide existing work, receipts and active assignments.
- `motive__hypothesis_create` records an explanation with `claim`, its basis in `reason`, and a distinguishing observation in `refute_if`. `knowledge_refs` supplies its evidence. Tasks can reference one or several hypotheses with `hypothesis_id` or `hypothesis_ids`.

### Goal Results and Missing Conditions

- `motive__goal_finish` submits the goal's result in `summary`, with supporting `knowledge_refs`. State what was established, actual coverage and limitations. Read the returned result before treating the submission as saved.
- `AskUserQuestion` obtains a missing requirement or decision. Keep questions specific to the work that depends on the answer.
