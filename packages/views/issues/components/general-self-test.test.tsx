import { expect, it, vi } from "vitest";
import { fireEvent, screen } from "@testing-library/react";
import { renderWithI18n } from "../../test/i18n";
import { GeneralSelfTest } from "./general-self-test";

it("requires explicit revision type and details", () => {
  const submit=vi.fn();
  renderWithI18n(<GeneralSelfTest submit={submit} />);
  const revise=screen.getByRole("button",{name:"Request changes"});
  expect(revise).toBeDisabled();
  fireEvent.change(screen.getByRole("textbox"),{target:{value:"fix"}});
  expect(revise).toBeDisabled();
  for (const kind of ["requirement","defect"]) {
    fireEvent.click(screen.getByDisplayValue(kind));
    fireEvent.click(revise);
    expect(submit).toHaveBeenLastCalledWith({choice:"revise",revision_kind:kind,note:"fix"});
  }
});
