import { expect, it, vi } from "vitest";
import { fireEvent, screen } from "@testing-library/react";
import { renderWithI18n } from "../../test/i18n";
import { DemandMaterials } from "./demand-materials";
import type { MaterialState } from "@multica/core/issues";

const state: MaterialState = {
  version: 2,
  handed_off: false,
  input: {
    task_id: "issue",
    run_id: "run",
    pmo: "FD-7",
    squad_kind: "frontend",
    source_revision: 2,
    requirement_text: "Add filter",
    sources: [],
  },
  basis: {
    version: 2,
    task_id: "issue",
    run_id: "run",
    pmo: "FD-7",
    source_revision: 2,
    revision: "a".repeat(64),
    basis_digest: "a".repeat(64),
    has_basis: true,
    requirement_text: "Add filter",
    materials: [],
    missing: [],
  },
  question: {
    kind: "materials-review",
    task_id: "issue",
    run_id: "run",
    source_revision: 2,
    question_id: "q",
    basis_digest: "a".repeat(64),
    available_actions: [
      "confirm_materials",
      "supplement_materials",
      "recheck_ui",
    ],
    display: "PRD acquired; UI not saved. Open the design and save.",
  },
};

it("submits explicit approval with the displayed revision and a stable retry id", () => {
  const submit = vi.fn();
  renderWithI18n(<DemandMaterials state={state} submit={submit} />);
  expect(screen.getByText(/PRD acquired; UI not saved/)).toBeVisible();
  const confirm = screen.getByRole("button", { name: "Confirm and continue" });
  fireEvent.click(confirm);
  fireEvent.click(confirm);
  expect(submit.mock.calls[0]?.[0]).toMatchObject({
    choice: "confirm_materials",
    question_id: "q",
    expected_source_revision: 2,
    basis_digest: "a".repeat(64),
    reply_id: expect.any(String),
  });
  expect(submit.mock.calls[1]).toEqual(submit.mock.calls[0]);
  fireEvent.click(screen.getByRole("button", { name: "Saved, check again" }));
  expect(submit.mock.calls[2]?.[0]).toMatchObject({ choice: "recheck_ui" });
  expect(submit.mock.calls[2]?.[0]).not.toHaveProperty("basis_digest");
});

it("cannot approve empty basis and accepts direct requirement text", () => {
  const submit = vi.fn();
  renderWithI18n(
    <DemandMaterials
      state={{
        ...state,
        basis: undefined,
        question: {
          ...state.question!,
          kind: "materials-input",
          available_actions: ["supplement_materials"],
        },
      }}
      submit={submit}
    />,
  );
  expect(
    screen.queryByRole("button", { name: "Confirm and continue" }),
  ).toBeNull();
  openForm("Requirement details");
  fireEvent.change(
    screen.getByRole("textbox", { name: "Requirement details" }),
    { target: { value: "Add a date filter" } },
  );
  fireEvent.click(screen.getByRole("button", { name: "Save and fetch again" }));
  expect(submit.mock.calls[0]?.[0]).toMatchObject({
    choice: "supplement_materials",
    requirement_text: "Add a date filter",
    expected_source_revision: 2,
  });
});

it.each([
  ["tech-doc", "Technical document"],
  ["prd", "PRD"],
  ["ui", "UI"],
])(
  "submits a typed %s source without replacing omitted text",
  (type, label) => {
    const submit = vi.fn();
    renderWithI18n(<DemandMaterials state={state} submit={submit} />);
    openForm(label);
    fireEvent.change(
      screen.getByRole("textbox", { name: /Material URL|Zhuque URL/ }),
      { target: { value: "https://example.feishu.cn/docx/source" } },
    );
    fireEvent.click(
      screen.getByRole("button", { name: "Save and fetch again" }),
    );
    expect(submit.mock.calls[0]?.[0]).toMatchObject({
      choice: "supplement_materials",
      sources: [{ type, url: "https://example.feishu.cn/docx/source" }],
      expected_source_revision: 2,
    });
    expect(submit.mock.calls[0]?.[0]).not.toHaveProperty("requirement_text");
  },
);

it("uses explicit source ids for removal and replacement", () => {
  const submit = vi.fn();
  renderWithI18n(
    <DemandMaterials
      state={{
        ...state,
        input: {
          ...state.input,
          sources: [
            {
              id: "original",
              type: "prd",
              url: "https://example.feishu.cn/docx/old",
            },
          ],
        },
      }}
      submit={submit}
    />,
  );
  openForm("PRD");
  fireEvent.click(screen.getByRole("button", { name: "Remove source" }));
  expect(submit.mock.calls[0]?.[0]).toMatchObject({
    source_operation: "remove",
    source_ids: ["original"],
  });
  fireEvent.click(screen.getByRole("button", { name: "Replace source" }));
  fireEvent.change(
    screen.getByRole("textbox", { name: /Material URL|Zhuque URL/ }),
    { target: { value: "https://example.feishu.cn/docx/new" } },
  );
  fireEvent.click(
    screen.getAllByRole("button", { name: "Replace source" })[1]!,
  );
  expect(submit.mock.calls[1]?.[0]).toMatchObject({
    source_operation: "replace",
    source_ids: ["original"],
    sources: [{ type: "prd", url: "https://example.feishu.cn/docx/new" }],
  });
});

it("keeps account entry available alongside review without approving materials", () => {
  const submit = vi.fn();
  renderWithI18n(
    <DemandMaterials
      state={{
        ...state,
        wait: {
          reason: "feishu-account",
          message: "Enter account",
          actions: ["answer"],
          task_id: "issue",
          question_id: "q",
          revision: 2,
        },
        question: {
          ...state.question!,
          available_actions: [...state.question!.available_actions, "answer"],
        },
      }}
      submit={submit}
    />,
  );
  fireEvent.change(screen.getByRole("textbox", { name: "Feishu username" }), {
    target: { value: "fixture" },
  });
  fireEvent.click(
    screen.getByRole("button", { name: "Submit answer and resume" }),
  );
  expect(submit.mock.calls[0]?.[0]).toMatchObject({
    choice: "answer",
    note: "fixture",
  });
  expect(submit.mock.calls[0]?.[0]).not.toHaveProperty("basis_digest");
});

it("separates explicit authorization resend from a read-only recheck", () => {
  const submit = vi.fn();
  renderWithI18n(
    <DemandMaterials
      state={{
        ...state,
        question: {
          ...state.question!,
          available_actions: ["resend_auth", "recheck_auth"],
        },
      }}
      submit={submit}
    />,
  );
  const resend = screen.getByRole("button", {
    name: "Request authorization again",
  });
  fireEvent.click(resend);
  fireEvent.click(resend);
  expect(submit.mock.calls[0]?.[0]).toMatchObject({
    choice: "resend_auth",
    question_id: "q",
    expected_source_revision: 2,
    reply_id: expect.any(String),
  });
  expect(submit.mock.calls[1]).toEqual(submit.mock.calls[0]);
  fireEvent.click(
    screen.getByRole("button", { name: "Authorized, check again" }),
  );
  expect(submit.mock.calls[2]?.[0]).toMatchObject({ choice: "recheck_auth" });
  expect(submit.mock.calls[2]?.[0]).not.toHaveProperty("basis_digest");
});

function openForm(name: string) {
  fireEvent.click(screen.getByRole("button", { name: "Add materials" }));
  fireEvent.click(screen.getByRole("radio", { name }));
}
const url =
  "https://zhuque.corp.qunar.com/jarvis/control/figma/check?pmo=FD-9&figmaKey=original";
const ui = { type: "ui", source_id: "design", source: url, status: "ready" };
const prd = {
  ...ui,
  type: "prd",
  source_id: "doc",
  source: "https://example.feishu.cn/docx/p",
};
function card(mode: string, empty = false) {
  const submit = vi.fn();
  const pending = mode === "pending-save" || mode === "partial";
  const ready = mode === "ready" || mode === "partial";
  const missing = {
    ...ui,
    source_id: "ui",
    source: pending ? url + "2" : "FD-7",
    status: "missing",
    acquisition_state: pending ? "pending-save" : mode,
    reason: mode === "lookup-error" ? "Service unavailable" : "",
  };
  renderWithI18n(
    <DemandMaterials
      submit={submit}
      state={{
        ...state,
        input: {
          ...state.input,
          interaction: true,
          requirement_text: "",
          sources: ready ? [{ id: "design", type: "ui", url }] : [],
        },
        basis: {
          ...state.basis!,
          requirement_text: "",
          has_basis: !empty,
          materials: ready
            ? [
                {
                  ...ui,
                  source_id: "design:m:promptRef",
                  source: "https://figma.com/file",
                },
                { ...ui, source_id: "design:m:frameRef" },
              ]
            : empty
              ? []
              : [prd],
          missing: mode === "ready" ? [] : [missing],
        },
        question: {
          ...state.question!,
          available_actions: [
            "confirm_materials",
            "supplement_materials",
            pending ? "recheck_ui" : "retry_ui",
          ],
        },
        wait: pending
          ? {
              reason: "ui-save",
              message: "Save",
              actions: ["recheck_ui"],
              task_id: "issue",
              question_id: "q",
              revision: 2,
            }
          : undefined,
      }}
    />,
  );
  for (const label of ["PRD", "UI", "Technical document", "Not provided"])
    expect(screen.getByText(label)).toBeVisible();
  return submit;
}
it.each(["ready", "partial"])(
  "opens only matching Zhuque links and confirms %s UI",
  (mode) => {
    const submit = card(mode);
    if (mode === "partial") {
      expect(screen.getByText("Partially available")).toBeVisible();
      fireEvent.click(screen.getByText("View (2)"));
      expect(screen.getByRole("link", { name: /Open Zhuque/ })).toHaveAttribute(
        "href",
        url + "2",
      );
    }
    expect(screen.getByRole("link", { name: /View/ })).toHaveAttribute(
      "href",
      url,
    );
    expect(submit).not.toHaveBeenCalled();
    fireEvent.click(screen.getByText("Confirm materials and continue"));
    expect(submit.mock.calls[0]?.[0]).not.toHaveProperty("ui_disposition");
  },
);
it.each(["none", "add", "retry"])(
  "requires an explicit missing UI choice: %s",
  (choice) => {
    const submit = card("lookup-error");
    expect(screen.getByText("Service unavailable")).toBeVisible();
    expect(screen.getAllByRole("radio")).toHaveLength(3);
    expect(screen.queryByRole("radio", { checked: true })).toBeNull();
    fireEvent.click(
      screen.getByLabelText(
        { none: /No, continue/, add: /Yes, add/, retry: /Yes, fetch/ }[choice]!,
      ),
    );
    if (choice === "add") {
      expect(screen.getAllByRole("textbox")).toHaveLength(1);
      fireEvent.change(screen.getByLabelText("Zhuque URL"), {
        target: { value: url },
      });
    }
    expect(submit).not.toHaveBeenCalled();
    fireEvent.click(
      screen.getByText(
        choice === "none"
          ? "Confirm and continue"
          : choice === "add"
            ? "Save and fetch again"
            : "Fetch again",
      ),
    );
    expect(submit.mock.calls[0]?.[0]).toMatchObject(
      choice === "none"
        ? { choice: "confirm_materials", ui_disposition: "none" }
        : choice === "add"
          ? { choice: "supplement_materials", sources: [{ type: "ui", url }] }
          : { choice: "retry_ui" },
    );
  },
);
it("keeps saving, rechecking and skipping separate", () => {
  const submit = card("pending-save");
  expect(screen.getByRole("link", { name: /Open Zhuque/ })).toHaveAttribute(
    "href",
    url + "2",
  );
  expect(submit).not.toHaveBeenCalled();
  fireEvent.click(screen.getByText("Saved, check again"));
  expect(submit.mock.calls[0]?.[0]).toMatchObject({ choice: "recheck_ui" });
  expect(submit.mock.calls[0]?.[0]).not.toHaveProperty("basis_digest");
  fireEvent.click(screen.getByText("Continue without UI"));
  expect(submit.mock.calls[1]?.[0]).toMatchObject({
    choice: "confirm_materials",
    ui_disposition: "none",
  });
});
it("cannot confirm without a basis and shares the inline form", () => {
  card("empty", true);
  expect(screen.getByText(/No materials available/)).toBeVisible();
  expect(screen.queryByLabelText(/No, continue/)).toBeNull();
  fireEvent.click(screen.getByText("Add Zhuque URL"));
  expect(screen.getByLabelText("Zhuque URL")).toBeVisible();
  fireEvent.click(screen.getByText("Cancel"));
  expect(screen.queryByRole("textbox")).toBeNull();
});

it.each(["feishu-permission", "materials-conflict"])(
  "prioritizes %s over a pending selection",
  (reason) => {
    const submit = vi.fn();
    const choice =
      reason === "materials-conflict" ? "recheck_conflict" : "recheck_auth";
    renderWithI18n(
      <DemandMaterials
        submit={submit}
        state={{
          ...state,
          input: { ...state.input, interaction: true },
          basis: {
            ...state.basis!,
            missing: [
              { ...ui, status: "missing", acquisition_state: "pending-save" },
            ],
          },
          wait: {
            reason,
            message: "Resolve first",
            actions: [choice],
            task_id: "issue",
            question_id: "q",
            revision: 2,
          },
          question: {
            ...state.question!,
            available_actions: [...state.question!.available_actions, choice],
          },
        }}
      />,
    );
    expect(screen.getByText("Resolve first")).toBeVisible();
    expect(screen.queryByText("Continue without UI")).toBeNull();
    expect(screen.queryByText("Saved, check again")).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: /check again/i }));
    expect(submit.mock.calls[0]?.[0]).toMatchObject({ choice });
  },
);

it.each(["https://figma.com/file", url + "&pmo=FD-7", url + "#bad"])(
  "offers supplementation without navigating to %s",
  (source) => {
    renderWithI18n(
      <DemandMaterials
        submit={vi.fn()}
        state={{
          ...state,
          input: { ...state.input, interaction: true },
          basis: { ...state.basis!, materials: [{ ...ui, source }] },
          question: { ...state.question!, basis_digest: "b".repeat(64) },
        }}
      />,
    );
    expect(screen.queryByRole("link")).toBeNull();
    expect(screen.queryByText("Confirm materials and continue")).toBeNull();
    fireEvent.click(screen.getByText("Add Zhuque URL"));
    expect(screen.getByLabelText("Zhuque URL")).toBeVisible();
  },
);
