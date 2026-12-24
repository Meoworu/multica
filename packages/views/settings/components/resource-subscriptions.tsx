"use client";

import { useContext, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { toast } from "sonner";
import { useCurrentWorkspace } from "@multica/core/paths";
import {
  LocalResourceContext,
  canConfirmResourceOperation,
  type LocalResourceHost,
  type ResourceOperation,
  type ResourceSubscription,
  resourceAccessOptions,
  resourceSubscriptionOptions,
  resourceSubscriptionsOptions,
  useResourceMutation,
} from "@multica/core/workspace";
import { Button } from "@multica/ui/components/ui/button";
import { Card, CardContent } from "@multica/ui/components/ui/card";
import { Checkbox } from "@multica/ui/components/ui/checkbox";
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "@multica/ui/components/ui/dialog";
import { Input } from "@multica/ui/components/ui/input";
import { Switch } from "@multica/ui/components/ui/switch";
import { Skeleton } from "@multica/ui/components/ui/skeleton";
import { useT } from "../../i18n";
import { SettingsTab } from "./settings-layout";

export function ResourceSubscriptionsTab() {
  const host = useContext(LocalResourceContext);
  const workspace = useCurrentWorkspace();
  if (!host || !workspace) return null;
  return <Subscriptions key={workspace.id} host={host} wsId={workspace.id} />;
}

function Subscriptions({ host, wsId }: { host: LocalResourceHost; wsId: string }) {
  const { t } = useT("settings");
  const access = useQuery(resourceAccessOptions(host, wsId));
  const list = useQuery(resourceSubscriptionsOptions(wsId));
  const [switching, setSwitching] = useState<ResourceSubscription | null>(null);
  const [branch, setBranch] = useState("");
  const [removing, setRemoving] = useState<ResourceSubscription | null>(null);
  const [adding, setAdding] = useState(false);
  const [trusted, setTrusted] = useState(false);
  const [automatic, setAutomatic] = useState(false);
  const [choice, setChoice] = useState<ResourceOperation | null>(null);
  const [runtime, setRuntime] = useState("");
  const [preview, setPreview] = useState<ResourceOperation | null>(null);
  const [reviewing, setReviewing] = useState(false);
  function showCandidate(result: ResourceOperation) {
    if (result.state === "runtime") {
      setChoice(result);
      setRuntime(result.runtimes.length === 1 ? result.runtimes[0]!.id : "");
      setAdding(true);
    } else if (canConfirmResourceOperation(result)) {
      setPreview(result);
      setReviewing(true);
    } else {
      fail();
    }
  }
  const fail = () => toast.error(t(($) => $.resources.failed));
  const command = useResourceMutation(host, wsId, (result, input) => {
    if (input.action === "check" && input.branch && result.state !== "failed") setSwitching(null);
    switch (result.state) {
      case "pending":
        setAdding(false);
        showCandidate(result);
        return;
      case "runtime":
        showCandidate(input.action === "check" ? { ...result, subscription_id: input.subscription_id } : result);
        return;
      case "unchanged":
        toast.info(t(($) => $.resources.unchanged));
        return;
      case "duplicate":
        toast.info(t(($) => $.resources.duplicate));
        break;
      case "applied":
        if (input.action !== "toggle" && !(input.action === "decision" && input.decision === "keep")) {
          toast.success(input.action === "install" || (input.action === "resume" && !input.subscription_id)
            ? t(($) => $.resources.installed)
            : t(($) => $.resources.updated), { description: result.reason });
        }
        break;
      case "removed":
        setRemoving(null);
        break;
      case "cancelled":
        break;
      default:
        if (input.action === "cancel" || result.code === "conflict") {
          setAdding(false);
          setReviewing(false);
        }
        toast.error([result.reason, result.path, result.recovery].filter(Boolean).join(" · ") || t(($) => $.resources.failed));
        return;
    }
    setAdding(false);
    setReviewing(false);
  }, fail);

  function cancel() {
    if (command.isPending) return;
    if (choice?.operation_id) command.mutate({ action: "cancel", operation_id: choice.operation_id, ...(choice.subscription_id && { subscription_id: choice.subscription_id }) });
    else setAdding(false);
  }

  function confirm(decision: "keep" | "apply") {
    if (!preview || !canConfirmResourceOperation(preview)) return;
    const { operation_id, subscription_id, revision, candidate_id, git_commit, manifest_sha256 } = preview;
    if (operation_id && subscription_id && revision && candidate_id && git_commit && manifest_sha256) {
      command.mutate({ action: "decision", decision, operation_id, subscription_id, revision, candidate_id, git_commit, manifest_sha256 });
    }
  }

  return (
    <SettingsTab
      scope="workspace"
      title={t(($) => $.resources.title)}
      actions={
        <Button size="sm" disabled={!access.data} onClick={() => setAdding(true)}>
          {t(($) => $.resources.add)}
        </Button>
      }
    >
      {access.data === false && !list.isError && !access.isError && (
        <div>
          <p className="text-muted-foreground">{t(($) => $.resources.offline)}</p>
          <Button variant="outline" onClick={() => void access.refetch()}>{t(($) => $.resources.retry)}</Button>
        </div>
      )}
      {access.isError || list.isError ? (
        <div>
          <p role="alert">{t(($) => $.resources.load_error)}</p>
          <Button variant="outline" onClick={() => { void access.refetch(); void list.refetch(); }}>
            {t(($) => $.resources.retry)}
          </Button>
        </div>
      ) : list.isPending ? (
        <Skeleton className="h-20 w-full" />
      ) : list.data.length === 0 ? (
        <p role="status" className="text-muted-foreground">{t(($) => $.resources.empty)}</p>
      ) : list.data.map((item) => (
        <SubscriptionCard
          key={item.id} item={item} wsId={wsId} enabled={Boolean(access.data)} busy={command.isPending}
          onSwitch={() => { setSwitching(item); setBranch(item.branch); }}
          onCheck={() => command.mutate({ action: "check", subscription_id: item.id, revision: item.revision })}
          onToggle={(value) => command.mutate({ action: "toggle", subscription_id: item.id, revision: item.revision, auto_update: value })}
          onReview={showCandidate} onRemove={() => setRemoving(item)}
        />
      ))}
      <Dialog open={Boolean(switching)} onOpenChange={(open) => {
        if (!open && !command.isPending) setSwitching(null);
      }}>
        <DialogContent>
          <DialogTitle>{t(($) => $.resources.switch_branch)}</DialogTitle>
          {switching && (
            <form className="space-y-4" onSubmit={(event) => {
              event.preventDefault();
              if (!branch.trim() || branch.trim() === switching.branch || command.isPending || !access.data) return;
              command.mutate({ action: "check", subscription_id: switching.id, revision: switching.revision, branch: branch.trim() });
            }}>
              <p className="break-all">{switching.repository} · {switching.branch} · {switching.directory}</p>
              <label className="block space-y-1">
                {t(($) => $.resources.branch)}
                <Input required autoComplete="off" disabled={command.isPending} value={branch} onChange={(event) => setBranch(event.target.value)} />
              </label>
              <DialogFooter>
                <Button type="button" variant="outline" disabled={command.isPending} onClick={() => setSwitching(null)}>{t(($) => $.resources.cancel)}</Button>
                <Button type="submit" disabled={command.isPending || !access.data || !branch.trim() || branch.trim() === switching.branch}>
                  {command.isPending ? t(($) => $.resources.checking) : t(($) => $.resources.preview)}
                </Button>
              </DialogFooter>
            </form>
          )}
        </DialogContent>
      </Dialog>
      <Dialog open={Boolean(removing)} onOpenChange={(open) => {
        if (!open && !command.isPending) setRemoving(null);
      }}>
        <DialogContent>
          <DialogTitle>{t(($) => $.resources.remove)}</DialogTitle>
          <p className="break-all">{removing?.name} · {removing?.branch}</p>
          <p>{t(($) => $.resources.remove_hint)}</p>
          <DialogFooter>
            <Button variant="outline" disabled={command.isPending} onClick={() => setRemoving(null)}>{t(($) => $.resources.cancel)}</Button>
            <Button variant="destructive" disabled={command.isPending} onClick={() => {
              if (removing) command.mutate({ action: "remove", subscription_id: removing.id, revision: removing.revision });
            }}>{t(($) => $.resources.remove)}</Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
      <Dialog open={reviewing} onOpenChange={setReviewing}>
        <DialogContent>
          <DialogTitle>{t(($) => $.resources.preview)}</DialogTitle>
          <p className="font-mono text-caption break-all">{preview?.git_commit}</p>
          <ul className="space-y-1 break-all">
            {preview?.changes.map((change) => <li key={change}>{change}</li>)}
          </ul>
          {!preview?.branch && <p className="text-muted-foreground">{t(($) => $.resources.keep_hint)}</p>}
          <DialogFooter>
            {preview?.branch ? (
              <Button variant="outline" disabled={command.isPending} onClick={() => {
                if (preview.operation_id) command.mutate({ action: "cancel", operation_id: preview.operation_id, subscription_id: preview.subscription_id });
              }}>{t(($) => $.resources.cancel)}</Button>
            ) : (
              <Button variant="outline" disabled={command.isPending} onClick={() => confirm("keep")}>{t(($) => $.resources.keep)}</Button>
            )}
            <Button disabled={command.isPending || !access.data} onClick={() => confirm("apply")}>{t(($) => $.resources.apply)}</Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
      <Dialog
        open={adding}
        onOpenChange={(open) => { if (!open) cancel(); }}
        onOpenChangeComplete={(open) => {
          if (!open) {
            setChoice(null);
            setTrusted(false);
            setAutomatic(false);
          }
        }}
      >
        <DialogContent showCloseButton={false}>
          <DialogHeader>
            <DialogTitle>{choice ? t(($) => $.resources.runtime) : t(($) => $.resources.add)}</DialogTitle>
          </DialogHeader>
          {choice ? (
            <>
              {choice.changes?.length > 0 && (
                <ul className="space-y-1 break-all">
                  {choice.changes.map((change) => <li key={change}>{change}</li>)}
                </ul>
              )}
              {choice.runtimes.length === 0 && <p>{t(($) => $.resources.no_runtime)}</p>}
              {choice.runtimes.map((option) => (
                <label key={option.id} className="flex items-center gap-2">
                  <input type="radio" name="runtime" checked={option.id === runtime} onChange={() => setRuntime(option.id)} />
                  {option.name}
                </label>
              ))}
              <DialogFooter>
                <Button variant="outline" disabled={command.isPending} onClick={cancel}>{t(($) => $.resources.cancel)}</Button>
                <Button disabled={!access.data || !runtime || !choice.operation_id || !choice.candidate_id ||
                  !choice.git_commit || !choice.manifest_sha256 || command.isPending}
                  onClick={() => {
                    const { operation_id, candidate_id, git_commit, manifest_sha256 } = choice;
                    if (operation_id && candidate_id && git_commit && manifest_sha256) {
                      command.mutate({ action: "resume", operation_id, candidate_id, git_commit, manifest_sha256, runtime_id: runtime, ...(choice.subscription_id && { subscription_id: choice.subscription_id }) });
                    }
                  }}>
                  {t(($) => $.resources.continue)}
                </Button>
              </DialogFooter>
            </>
          ) : (
            <form className="space-y-4" onSubmit={(event) => {
              event.preventDefault();
              if (!trusted || command.isPending || !access.data) return;
              const data = new FormData(event.currentTarget);
              command.mutate({
                action: "install", repository: String(data.get("repository")).trim(),
                branch: String(data.get("branch")), directory: String(data.get("directory")),
                trust: true, auto_update: automatic,
              });
            }}>
              <fieldset disabled={command.isPending} className="space-y-3">
                <label className="block space-y-1">
                  {t(($) => $.resources.repository)}
                  <Input required onChange={() => setTrusted(false)} name="repository" autoComplete="off" placeholder="https://example.org/team/project.git" />
                </label>
                <label className="block space-y-1">
                  {t(($) => $.resources.branch)}
                  <Input required onChange={() => setTrusted(false)} name="branch" defaultValue="main" />
                </label>
                <label className="block space-y-1">
                  {t(($) => $.resources.directory)}
                  <Input required onChange={() => setTrusted(false)} name="directory" defaultValue="multica" />
                </label>
                <label className="flex items-center gap-2">
                  <Checkbox checked={automatic} onCheckedChange={setAutomatic} />
                  {t(($) => $.resources.auto)}
                </label>
                <label className="flex items-center gap-2">
                  <Checkbox checked={trusted} onCheckedChange={setTrusted} />
                  {t(($) => $.resources.trust)}
                </label>
              </fieldset>
              <DialogFooter>
                <Button type="button" variant="outline" disabled={command.isPending} onClick={cancel}>{t(($) => $.resources.cancel)}</Button>
                <Button type="submit" disabled={!trusted || !access.data || command.isPending}>{t(($) => $.resources.install)}</Button>
              </DialogFooter>
            </form>
          )}
        </DialogContent>
      </Dialog>
    </SettingsTab>
  );
}

function SubscriptionCard({ wsId, item, enabled, busy, onCheck, onSwitch, onToggle, onReview, onRemove }: {
  wsId: string;
  item: ResourceSubscription;
  enabled: boolean;
  busy: boolean;
  onRemove: () => void;
  onCheck: () => void;
  onSwitch: () => void;
  onToggle: (value: boolean) => void;
  onReview: (value: ResourceOperation) => void;
}) {
  const { t } = useT("settings");
  const [open, setOpen] = useState(false);
  const status = {
    idle: t(($) => $.resources.installed),
    cancelled: t(($) => $.resources.cancel),
    resource_binding_invalid: t(($) => $.resources.resource_binding_invalid),
    git_failed: t(($) => $.resources.failed),
    invalid_package: t(($) => $.resources.invalid_package),
    digest_mismatch: t(($) => $.resources.invalid_package),
    source_changed: t(($) => $.resources.source_changed),
    installed: t(($) => $.resources.installed),
    applied: t(($) => $.resources.installed),
    checking: t(($) => $.resources.checking),
    pending: t(($) => $.resources.pending),
    runtime: t(($) => $.resources.runtime),
    unchanged: t(($) => $.resources.unchanged),
    failed: t(($) => $.resources.failed),
  };
  const state = item.pending?.state ?? item.check_result;
  return (
    <Card role="group" aria-label={item.name + " · " + item.branch}>
      <CardContent className="space-y-2 break-words">
        <h3 className="text-title-sm font-medium">{item.name}</h3>
        <p className="text-muted-foreground">{item.branch} · {item.version}</p>
        <p>{t(($) => $.resources.counts, item.counts)}</p>
        <p className="text-caption text-muted-foreground">
          {item.checked_at && new Date(item.checked_at).toLocaleString()} {Object.hasOwn(status, state) ? status[state as keyof typeof status] : t(($) => $.resources.unknown)}
        </p>
        <div className="flex flex-wrap items-center gap-2">
          <label className="mr-auto flex items-center gap-2">
            <Switch size="sm" checked={item.auto_update} onCheckedChange={onToggle}
              disabled={busy || !item.authorized || (!enabled && !item.auto_update)} />
            {t(($) => $.resources.auto)}
          </label>
          {item.pending && (
            <Button variant="outline" size="sm" disabled={busy || !enabled || !item.authorized}
              onClick={() => item.pending && onReview({ ...item.pending, subscription_id: item.id })}>
              {item.pending.state === "runtime" ? t(($) => $.resources.runtime) : t(($) => $.resources.preview)}
            </Button>
          )}
          <Button variant="outline" size="sm" disabled={busy || !enabled || !item.authorized} onClick={onCheck}>{t(($) => $.resources.check)}</Button>
          <Button variant="outline" size="sm" disabled={busy || !enabled || !item.authorized} onClick={onSwitch}>{t(($) => $.resources.switch_branch)}</Button>
          <Button variant="outline" size="sm" onClick={() => setOpen(true)}>{t(($) => $.resources.details)}</Button>
          <Button size="sm" variant="ghost" disabled={busy || !item.authorized} onClick={onRemove}>{t(($) => $.resources.remove)}</Button>
        </div>
        <Dialog open={open} onOpenChange={setOpen}>
          <DialogContent className="sm:max-w-lg">
            <DialogTitle>{item.name}</DialogTitle>
            <ResourceDetails wsId={wsId} id={item.id} />
          </DialogContent>
        </Dialog>
      </CardContent>
    </Card>
  );
}

function ResourceDetails({ wsId, id }: { wsId: string; id: string }) {
  const { t } = useT("settings");
  const detail = useQuery(resourceSubscriptionOptions(wsId, id));
  if (detail.isPending) return <Skeleton className="h-24 w-full" />;
  if (!detail.data) return (
    <div>
      <p role="alert">{t(($) => $.resources.load_error)}</p>
      <Button variant="outline" onClick={() => void detail.refetch()}>{t(($) => $.resources.retry)}</Button>
    </div>
  );
  const pack = detail.data;
  return (
    <div className="space-y-3 break-all">
      <p>{pack.repository} · {pack.branch} · {pack.directory}</p>
      <p className="font-mono text-caption">{t(($) => $.resources.commit)} {pack.git_commit}<br />{t(($) => $.resources.digest)} {pack.manifest_sha256}</p>
      {pack.resources.map((resource) => (
        <div key={resource.kind + resource.id} className="border-t border-surface-border pt-3">
          <h4 className="font-medium">{resource.name} · {resource.key} {resource.version}</h4>
          {resource.kind === "workflow" && (
            <p>{resource.steps?.length ? resource.steps.map((step) => step.status_key).join(" → ") : t(($) => $.resources.definition)}</p>
          )}
          {resource.kind === "workflow" && pack.workflow_roles?.[resource.id]?.length ? (
            <ul>
              {pack.workflow_roles[resource.id]?.map(({ role, agent_id, name }) => (
                <li key={role}>{role} → {name} · {agent_id}</li>
              ))}
            </ul>
          ) : <p>{resource.bindings.join(" · ")}</p>}
          <ul className="font-mono text-caption text-muted-foreground">
            {resource.files.map((file) => <li key={file}>{file}</li>)}
          </ul>
        </div>
      ))}
    </div>
  );
}
