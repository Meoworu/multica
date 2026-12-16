import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { LocalResourceContext, type LocalResourceHost } from "@multica/core/workspace";
import { renderWithI18n } from "../../test/i18n";
import { ResourceSubscriptionsTab } from "./resource-subscriptions";

export const resourceCard = {
  id: "pack", revision: 1, name: "Fixture", branch: "main", version: "1",
  repository: "https://example.org/team/project", directory: "multica",
  counts: { skills: 1, agents: 1, squads: 1, workflows: 1 },
  checked_at: null, check_result: "installed", auto_update: false, authorized: true,
  git_commit: "a".repeat(40), manifest_sha256: "b".repeat(64),
  resources: [],
};

export const pending = {
  state: "pending", operation_id: "operation", subscription_id: "pack", candidate_id: "candidate",
  revision: 1, git_commit: "b".repeat(40), manifest_sha256: "c".repeat(64), changes: ["scripts/read.js"],
};

export function mountResourceTab(invoke: LocalResourceHost["invoke"]) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return renderWithI18n(
    <QueryClientProvider client={client}>
      <LocalResourceContext.Provider value={{ invoke }}>
        <ResourceSubscriptionsTab />
      </LocalResourceContext.Provider>
    </QueryClientProvider>,
  );
}
