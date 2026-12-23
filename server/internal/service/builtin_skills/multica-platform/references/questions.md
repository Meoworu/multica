# Questions

Asking a person for a decision with a question card (MUL-7067).

When the brief offers `multica issue question ask`, a decision only a person
can make becomes a question card instead of prose. People pick options or
write their own answer and submit the card once; the first answer wins.

```bash
multica issue question ask <issue-id> --file questions.json --content-file why.md --parent <comment-id>
```

```json
{"questions": [{"id": "scope", "type": "single", "title": "Which orders should the export include?",
  "options": [{"id": "filtered", "label": "Current filter", "description": "Downloads right away", "recommended": true},
              {"id": "all", "label": "All orders", "description": "Built in the background"}]}]}
```

- 1–4 related questions per card, 2–6 options each; `type` is `single`
  (default) or `multiple`; `allow_other` (default false) offers a written
  answer. `--help` has the full rules.
- Ask under the same `--parent` your reply would use. A comment-triggered run
  asks under its trigger comment.
- The question is your reply for that thread. End the turn after it succeeds:
  no second comment there, no status change, no waiting or polling.
- The answer arrives as the person's reply directly under the question and
  starts your next run. It names each question title and the chosen option
  labels and ids (`- Current filter (`filtered`)`), or `- Other: ...` for a
  written answer. A plain reply under the question is discussion: it neither
  answers nor starts you. Only the issue initiator with permission to start you can answer; if the
  answer is deleted, the question opens again.
- Explain each option’s impact and the reason for any recommendation.
  Set allow_supplement to true for optional notes alongside selected options.
  Never preselect a recommendation or treat a note as approval.
- On failure retain the file, parent and Idempotency-Key. Retry the identical
  request from the original run. Never switch to a text reply.
