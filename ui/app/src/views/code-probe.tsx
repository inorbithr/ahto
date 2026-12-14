// The probe form of the file page: loads when a person opens it, with debug.ts (study 0073, follow-up 2026-12-14).
import { cn } from "@inorbithr/ui/frame/cn";
import { useState, type ReactNode } from "react";
import { formatCode, shortRef } from "../code-route.ts";
import { createProbe, debuggerAt, PROBE_CAPTURE, PROBE_LIMITS, PROBE_SECRETS, probeProblem, RECORD_LIMITS, siteProblem, type Probe, type ProbeKind } from "../debug.ts";
import { Facts, FIELD, InspectorHead, outlineButton, primaryButton, ReadFailed, Seg, useMedia, WIDE } from "../parts.tsx";
import type { ProbeBuild } from "./code-file.tsx";
import { RightPanel, Sec } from "./workbench.tsx";

/**
 * Ask for a probe on one line, as the Debugger canvas's Probe inspector: what it does (a snapshot or a
 * logpoint), where (the line and a running build of this repository), what a hit keeps, which names are
 * masked, and when it ends. Every limit shown is the gateway's or the Go SDK's (test/debug.test.ts reads
 * both). Nothing runs until a person approves it on the Debugger's Probes tab. In the inspector at xl;
 * above the file below it.
 */
export default function ProbeForm({ repo, commit, path, line, pb, close }: { repo: string; commit: string; path: string; line: number; pb: ProbeBuild; close: () => void }) {
  const wide = useMedia(WIDE);
  const { t, builds, row, keyOf, setPick } = pb;
  const [kind, setKind] = useState<ProbeKind>("snapshot");
  const [message, setMessage] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [made, setMade] = useState<Probe | null>(null);
  const ask = { service: row?.service ?? "", version: row?.build.version ?? "", file: path, line, kind, ...(kind === "logpoint" ? { message } : {}) };
  const problem = siteProblem(pb.sites, line) || probeProblem(ask);
  const send = () => {
    if (problem || busy) return;
    setBusy(true);
    setError("");
    createProbe(ask)
      .then(setMade, (err: unknown) => setError(err instanceof Error ? err.message : String(err)))
      .finally(() => setBusy(false));
  };
  const other = row && row.build.commit && row.build.commit !== commit ? row.build.commit : "";
  const link = "text-foreground underline underline-offset-2";
  let body: ReactNode;
  if (made) {
    body = (
      <p className="px-4 py-3.5 text-[13px]">
        Probe on line {made.line} sent for {made.service} {made.version}. It waits for a person to approve it.{" "}
        <a className={link} href={debuggerAt("probes", { service: made.service, probe: made.id })}>
          Open it in Probes
        </a>
      </p>
    );
  } else if (!t.data && t.loading) {
    body = <p className="text-muted-foreground px-4 py-3.5 text-[13px]">Reading the running builds…</p>;
  } else if (!t.data) {
    body = <ReadFailed title="Could not read the running builds" error={t.error ?? ""} retry={t.reload} className="m-4" />;
  } else if (!builds.length) {
    body = (
      <p className="text-muted-foreground px-4 py-3.5 text-[13px]">
        No running build of this repository has reported to this gateway. A build reports once it sends traces with its
        repository and commit.{" "}
        <a className={link} href={debuggerAt()}>
          Open the Debugger
        </a>
      </p>
    );
  } else {
    body = (
      <form
        className="flex flex-col"
        onSubmit={(e) => {
          e.preventDefault();
          send();
        }}
      >
        <Sec sentence title="What it does">
          <Seg
            label="What the probe does"
            value={kind}
            onChange={setKind}
            options={[
              ["snapshot", "Snapshot"],
              ["logpoint", "Logpoint"],
              ["record", "Record"],
            ]}
          />
          <p className="text-muted-foreground mt-2 text-[12.5px]">
            {kind === "snapshot"
              ? "Records the values the service passes at this line, each time it runs."
              : kind === "record"
                ? `When this line runs, follows that call: each probe site it runs, in this function or the ones it calls, is one step with its values, for up to ${RECORD_LIMITS.steps} steps or ${RECORD_LIMITS.seconds} s. Step through it afterwards.`
                : "Writes one log line each time this line runs, with {name} filled from the values the service passes."}
          </p>
          {kind === "logpoint" ? (
            <input
              className={cn(FIELD, "mt-2 h-8 w-full font-mono text-[12px]")}
              value={message}
              maxLength={PROBE_LIMITS.message}
              placeholder="total is {total} for {cart}"
              aria-label="Log message"
              onChange={(e) => setMessage(e.target.value)}
            />
          ) : null}
        </Sec>
        <Sec sentence title="Where">
          <p className="font-mono text-[12px] break-all">
            {path}:{line}
          </p>
          <label className="mt-2.5 flex flex-col gap-1 text-[12.5px]">
            <span className="text-muted-foreground">Running build</span>
            <select className={cn(FIELD, "h-8 w-full")} value={row ? keyOf(row) : ""} onChange={(e) => setPick(e.target.value)}>
              {builds.map((b) => (
                <option key={keyOf(b)} value={keyOf(b)}>
                  {b.service} {b.build.version}
                  {b.build.commit ? ` (${shortRef(b.build.commit)})` : ""}
                </option>
              ))}
            </select>
          </label>
          {other ? (
            <p className="text-warning mt-2 text-[12px]">
              This build runs commit {shortRef(other)}, not the one shown, so line {line} may hold other code.{" "}
              <a className="underline underline-offset-2" href={formatCode({ view: "blob", repo, ref: other, path, lines: { from: line, to: line } })}>
                See line {line} at {shortRef(other)}
              </a>
            </p>
          ) : row?.build.commit === commit ? (
            <p className="text-muted-foreground mt-2 text-[12px]">
              {row.build.modified
                ? `This build runs the commit shown with changes on top, so line ${line} may differ.`
                : `This build runs the commit shown, so the probe lands on line ${line} as you see it.`}
            </p>
          ) : null}
        </Sec>
        <Sec sentence title="Keep">
          <Facts
            sans
            rows={[
              ["Depth", `${PROBE_CAPTURE.depth} levels of nested values`],
              ["Size", `about ${PROBE_CAPTURE.bytes >> 10} KB a hit`],
              ["Strings", `up to ${PROBE_CAPTURE.string} bytes each`],
            ]}
          />
        </Sec>
        <Sec sentence title="Masked before it leaves the service">
          <ul className="flex flex-wrap gap-1" aria-label="Names that are masked">
            {PROBE_SECRETS.map((w) => (
              <li key={w} className="bg-muted text-muted-foreground rounded border px-1.5 py-px font-mono text-[11px]">
                {w}
              </li>
            ))}
          </ul>
          <p className="text-muted-foreground mt-2 text-[12px]">
            A value whose name holds one of these, in any case, is sent as [redacted]. The service names more with Redact in
            its probe config.
          </p>
        </Sec>
        <Sec sentence title="Ends after">
          <Facts
            sans
            rows={[
              kind === "record" ? ["Steps", `${RECORD_LIMITS.hits} over all its recordings`] : ["Hits", `${PROBE_LIMITS.hits}`],
              ["Time", `${PROBE_LIMITS.minutes} min after approval`],
              ["Approval", `waits up to ${PROBE_LIMITS.minutes} min`],
              ["Per build", `${PROBE_LIMITS.perBuild} probes at once`],
            ]}
          />
        </Sec>
        <div className="flex flex-col gap-2.5 px-4 py-3.5">
          {error ? (
            <div role="alert" className="text-destructive text-[12px]">
              {error}
            </div>
          ) : null}
          <div className="flex items-center justify-end gap-2">
            <button type="button" className={outlineButton} onClick={close}>
              Cancel
            </button>
            <button type="submit" className={primaryButton} disabled={!!problem || busy} title={problem || undefined}>
              {busy ? "Sending…" : "Ask for approval"}
            </button>
          </div>
          {pb.siteError ? <p className="text-muted-foreground text-right text-[12px]">The build's probe sites could not be read, so any line is asked for.</p> : null}
          {problem && problem !== "Pick a line." ? <p className="text-muted-foreground text-right text-[12px]">{problem}</p> : null}
          <p className="text-muted-foreground text-[12px]">
            Nothing runs until a person approves it in the browser. Asking, approving and removing are journaled. The service
            must mark this line with the Go probe SDK.
          </p>
        </div>
      </form>
    );
  }
  const head = <InspectorHead sentence title={`New probe · line ${line}`} onClose={close} />;
  return wide ? (
    <RightPanel open>
      <section aria-label={`Probe on line ${line}`}>
        {head}
        {body}
      </section>
    </RightPanel>
  ) : (
    <section aria-label={`Probe on line ${line}`} className="bg-card max-h-[60vh] shrink-0 overflow-auto border-b">
      {head}
      {body}
    </section>
  );
}
