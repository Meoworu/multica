import { fireEvent, screen } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import { renderWithI18n } from "../../test/i18n";
import { UISessionCard } from "./ui-session-card";

const mutate = vi.hoisted(() => vi.fn());
vi.mock("@multica/core/issues", () => ({ useUIAction: () => ({ mutate }) }));

it("distinguishes acknowledging a report from accepting the selected cases", () => {
  const actions = ["ack", "accept"];
  const item = {
    workspace_id: "ws",
    issue_id: "issue",
    revision: 4,
    state: {
      candidate_tree: "tree",
      ui_session: {
        session_id: "session",
        round: 2,
        candidate: "tree",
        prompt: {
          id: "prompt",
          step: "report" as const,
          device: "device",
          lines: ["Passed"],
          actions,
          report_digest: "digest",
        },
      },
    },
  };
  renderWithI18n(
    <UISessionCard
      item={item}
      card={{ id: "card", allowed_actions: actions }}
    />,
  );
  for (const [name, action] of [
    ["Acknowledge report", "ack"],
    ["Confirm selected cases passed", "accept"],
  ] as const) {
    fireEvent.click(screen.getByText(name));
    fireEvent.click(screen.getByTestId("agent-question-submit"));
    expect(mutate).toHaveBeenLastCalledWith({
      id: "card",
      input: expect.objectContaining({ action, report_digest: "digest" }),
    });
  }
  expect(mutate.mock.calls[0]?.[0].input.reply_id).not.toBe(
    mutate.mock.calls[1]?.[0].input.reply_id,
  );
});

it("submits the selected UI case IDs through the shared multiple choice card", () => {
  const actions = ["select"];
  const item = {
    workspace_id: "ws",
    issue_id: "issue",
    revision: 2,
    state: {
      candidate_tree: "tree",
      ui_session: {
        session_id: "session",
        round: 1,
        candidate: "tree",
        prompt: {
          id: "scope",
          step: "selection" as const,
          device: "device",
          lines: [],
          actions,
          cases: { a: "Search", b: "Book" },
        },
      },
    },
  };
  renderWithI18n(
    <UISessionCard
      item={item}
      card={{ id: "scope", allowed_actions: actions }}
    />,
  );
  fireEvent.click(screen.getByText("b · Book"));
  fireEvent.click(screen.getByTestId("agent-question-submit"));
  expect(mutate).toHaveBeenLastCalledWith({
    id: "scope",
    input: expect.objectContaining({ action: "select", case_ids: ["b"] }),
  });
});
