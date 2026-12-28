import { useEffect, useRef, useState } from "react";
import { Loader2, Play, RotateCcw, Square } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import { pendingPower } from "@/components/phase.utils";
import { RetiringBadge } from "@/components/Retirement";
import { StopCountdown } from "@/components/StopCountdown";
import { api, humanizeError } from "@/lib/api";
import { isDisabledLobbyServer, SystemSpace } from "@/lib/capabilities";
import { diskBlockedText } from "@/lib/diskRefusal";
import { DesiredState as DesiredStates, isServerLive, ServerPhase } from "@/lib/domain";
import { useCapabilities } from "@/lib/features";
import { useConfirmArmed } from "@/lib/hooks";
import type { DesiredState, Phase, RetireState, ServerDiskUsage } from "@/lib/types";
import { cn } from "@/lib/utils";

/** How long a sent wake or stop shows as in progress when the view never reflects it. */
export const SUBMITTED_HOLD_MS = 20_000;

/** How often a sent call asks the parent to refetch until its view shows it. */
const SUBMITTED_RECHECK_MS = 2_000;

interface Props {
  name: string;
  phase: Phase;
  /** What the server was last asked to be; without it the phase alone decides. */
  desiredState?: DesiredState;
  /** Its start Failed while meant to run: offer a retry and a stop. */
  failed?: boolean;
  playersOnline?: number;
  /** The operator cannot read the player count, so players may be online. */
  playerCountUnknown?: boolean;
  /** Set while an announced stop can still be cancelled. */
  stopsInSeconds?: number;
  /** A pending retirement: nothing starts the server until it is cancelled, so a badge replaces the control. */
  retiring?: RetireState;
  diskFull?: boolean;
  /** Names the reason and the usage while diskFull blocks the start. */
  disk?: ServerDiskUsage;
  /** Offer only ways down, for a page that needs the server stopped (the file editor). */
  stopOnly?: boolean;
  allowRestart?: boolean;
  quiet?: boolean;
  /** Called after the wake or stop was accepted, so the parent refetches. */
  onChanged: () => void;
  size?: "sm" | "default";
  className?: string;
}

const IN_PROGRESS_LABEL_KEY: Record<"wake" | "stop" | "restart", string> = {
  wake: "waking",
  stop: "stopping",
  restart: "restarting",
};

function resolveConfirmLabelKey(isBusy: boolean, confirming: "stop" | "restart"): string {
  if (isBusy) return IN_PROGRESS_LABEL_KEY[confirming];
  return confirming;
}

function resolveConfirmQuestionKey(opts: {
  name: string;
  confirming: "stop" | "restart";
  players: number;
  countUnknown: boolean;
}): string {
  const { name, confirming, players, countUnknown } = opts;
  if (name === SystemSpace.Login) return `${confirming}_confirm_login`;
  if (players > 0) return `${confirming}_confirm_players`;
  return countUnknown ? `${confirming}_confirm_unknown` : `${confirming}_confirm_none`;
}

function resolveConfirmIcon(isBusy: boolean, confirming: "stop" | "restart", spinner: React.ReactNode): React.ReactNode {
  if (isBusy) return spinner;
  return confirming === "restart" ? <RotateCcw /> : <Square />;
}

function isSubmittedCaughtUp(opts: {
  submitted: "wake" | "stop" | "restart" | null;
  diskFull: boolean;
  on: boolean;
  failed: boolean;
  phase: Phase;
}): boolean {
  if (opts.diskFull && opts.submitted !== "stop") return true;
  switch (opts.submitted) {
    case "wake":
      return opts.on && !opts.failed;
    case "stop":
      return !opts.on;
    case "restart":
      return opts.phase !== ServerPhase.Running;
    default:
      return true;
  }
}

// Confirm a stop that may disconnect players, including when their count is unknown.
export function PowerButton({
  name,
  phase,
  desiredState,
  failed = false,
  playersOnline,
  playerCountUnknown,
  stopsInSeconds,
  retiring,
  diskFull = false,
  disk,
  stopOnly = false,
  allowRestart = false,
  quiet = false,
  onChanged,
  size = "sm",
  className,
}: Props) {
  const { t } = useTranslation("servers");
  const caps = useCapabilities();
  const effectiveStopOnly = stopOnly || isDisabledLobbyServer(name, caps);
  const [busy, setBusy] = useState<"wake" | "stop" | "restart" | null>(null);
  const [submitted, setSubmitted] = useState<"wake" | "stop" | "restart" | null>(null);
  const [confirming, setConfirming] = useState<"stop" | "restart" | null>(null);
  const armed = useConfirmArmed(confirming !== null);
  const [error, setError] = useState<string | null>(null);
  const changed = useRef(onChanged);
  useEffect(() => {
    changed.current = onChanged;
  }, [onChanged]);

  const pending = pendingPower({ phase, desiredState });
  const on = desiredState ? desiredState === DesiredStates.Running : isServerLive(phase);

  const caughtUp = isSubmittedCaughtUp({ submitted, diskFull, on, failed, phase });
  useEffect(() => {
    if (submitted === null) return;
    if (caughtUp) {
      setSubmitted(null);
      return;
    }
    const recheck = window.setInterval(() => changed.current(), SUBMITTED_RECHECK_MS);
    const hold = window.setTimeout(() => setSubmitted(null), SUBMITTED_HOLD_MS);
    return () => {
      window.clearInterval(recheck);
      window.clearTimeout(hold);
    };
  }, [submitted, caughtUp]);

  async function run(kind: "wake" | "stop" | "restart") {
    if (busy || (diskFull && kind !== "stop") || (effectiveStopOnly && kind !== "stop")) return;
    setBusy(kind);
    setError(null);
    try {
      await api[kind](name);
      setConfirming(null);
      setSubmitted(kind);
      onChanged();
    } catch (e) {
      setError(humanizeError(e));
    } finally {
      setBusy(null);
    }
  }

  const players = playersOnline ?? 0;
  const countUnknown = playerCountUnknown === true;
  // The login space never reports a player count.
  const askFirst = name === SystemSpace.Login || players > 0 || countUnknown;
  const spinner = <Loader2 className="animate-spin" />;
  const quietSlot = "grid w-[58px] grid-cols-2 items-center gap-0.5";
  const quietIconBtn = "h-7 w-7 border-transparent p-0";

  const stopButton = (variant: "destructive" | "outline", onClick: () => void, slotClass?: string) => {
    const label = busy === "stop" ? t("stopping") : t("stop");
    if (quiet && variant === "outline") {
      return (
        <Button
          size="icon"
          variant="ghost"
          onClick={onClick}
          disabled={busy !== null}
          aria-label={label}
          title={label}
          className={cn(quietIconBtn, "text-muted-foreground/75 hover:bg-destructive/12 hover:text-destructive", slotClass)}
        >
          {busy === "stop" ? spinner : <Square />}
        </Button>
      );
    }
    return (
      <Button
        size={size}
        variant={variant}
        onClick={onClick}
        disabled={busy !== null}
        className={variant === "outline" ? "hover:border-destructive/40 hover:text-destructive" : undefined}
      >
        {busy === "stop" ? spinner : <Square />}
        {label}
      </Button>
    );
  };
  const wakeActionButton = (
    label: string,
    icon: React.ReactNode,
    onClick: () => void,
    disabled: boolean,
    slotClass?: string,
  ) => {
    if (quiet) {
      return (
        <Button
          size="icon"
          variant="ghost"
          onClick={onClick}
          disabled={disabled}
          aria-label={label}
          title={label}
          className={cn(quietIconBtn, "text-primary hover:bg-primary/12 hover:text-primary", slotClass)}
        >
          {busy === "wake" ? spinner : icon}
        </Button>
      );
    }
    return (
      <Button size={size} variant="default" onClick={onClick} disabled={disabled}>
        {busy === "wake" ? spinner : icon}
        {label}
      </Button>
    );
  };
  // inProgress is a server on its way somewhere with nothing to press meanwhile.
  const inProgress = (kind: "wake" | "stop" | "restart") => {
    const label = t(IN_PROGRESS_LABEL_KEY[kind]);
    if (quiet) {
      return (
        <div className={quietSlot}>
          <Button
            size="icon"
            variant="ghost"
            aria-label={label}
            title={label}
            className={cn(quietIconBtn, "col-start-2 text-muted-foreground")}
            disabled
          >
            {spinner}
          </Button>
        </div>
      );
    }
    return (
      <Button size={size} variant={kind === "stop" ? "outline" : "default"} disabled>
        {spinner}
        {label}
      </Button>
    );
  };

  let control;
  if (retiring) {
    control = <RetiringBadge retiring={retiring} />;
  } else if (submitted !== null) {
    control = inProgress(submitted);
  } else if (failed && effectiveStopOnly) {
    control = quiet ? <div className={quietSlot}>{stopButton("outline", () => void run("stop"), "col-start-2")}</div> : stopButton("outline", () => void run("stop"));
  } else if (failed) {
    // Retry and stop stay side by side: a row of actions that wraps moves them as one.
    control = (
      <div className={quiet ? quietSlot : "flex items-center justify-end gap-1.5"}>
        {wakeActionButton(
          busy === "wake" ? t("retrying_start") : t("retry_start"),
          <RotateCcw />,
          () => void run("wake"),
          busy !== null || diskFull,
          "col-start-1",
        )}
        {stopButton("outline", () => void run("stop"), "col-start-2")}
      </div>
    );
  } else if (desiredState === "Hibernated" && phase !== "Hibernated") {
    control = quiet ? (
      <div className={quietSlot}>
        <Button size="icon" variant="ghost" aria-label={t("hibernating")} title={t("hibernating")} className={cn(quietIconBtn, "col-start-2 text-muted-foreground")} disabled>
          {spinner}
        </Button>
      </div>
    ) : (
      <Button size={size} variant="outline" disabled>
        {spinner}
        {t("hibernating")}
      </Button>
    );
  } else if (desiredState === "Hibernated") {
    control = (
      <div className={quiet ? quietSlot : "flex items-center justify-end gap-1.5"}>
        {!effectiveStopOnly &&
          wakeActionButton(
            busy === "wake" ? t("resuming") : t("resume"),
            <Play />,
            () => void run("wake"),
            busy !== null || diskFull,
            "col-start-1",
          )}
        {stopButton("outline", () => void run("stop"), "col-start-2")}
      </div>
    );
  } else if (stopsInSeconds && !effectiveStopOnly) {
    control = (
      <StopCountdown
        name={name}
        seconds={stopsInSeconds}
        quiet={quiet}
        size={size}
        ended={inProgress("stop")}
        onChanged={onChanged}
      />
    );
  } else if (pending === "stop" || (phase === "Stopping" && pending === null)) {
    control = inProgress("stop");
  } else if (!effectiveStopOnly && pending === "start" && phase === "Stopping") {
    // Woken while stopping: the operator brings it back up once it is down.
    control = inProgress("wake");
  } else if (!effectiveStopOnly && !on) {
    const btn = wakeActionButton(
      busy === "wake" ? t("waking") : t("wake"),
      <Play />,
      () => void run("wake"),
      busy !== null || diskFull,
      "col-start-1",
    );
    control = quiet ? <div className={quietSlot}>{btn}</div> : btn;
  } else if (confirming) {
    control = (
      <div role="alert" className="flex animate-pop-in flex-wrap items-center justify-end gap-2">
        <span className="text-xs font-medium text-foreground">
          {t(resolveConfirmQuestionKey({ name, confirming, players, countUnknown }), { count: players })}
        </span>
        <Button size={size} variant="outline" onClick={() => setConfirming(null)} disabled={busy !== null}>
          {t("common:cancel")}
        </Button>
        <Button
          size={size}
          variant="destructive"
          onClick={() => void run(confirming)}
          disabled={busy !== null || !armed || (diskFull && confirming === "restart")}
        >
          {resolveConfirmIcon(busy === confirming, confirming, spinner)}
          {t(resolveConfirmLabelKey(busy === confirming, confirming))}
        </Button>
      </div>
    );
  } else {
    control = (
      <div className={quiet ? quietSlot : "flex flex-wrap items-center justify-end gap-2"}>
        {allowRestart && !effectiveStopOnly && phase === "Running" && (
          <Button size={size} variant="outline" onClick={() => (askFirst ? setConfirming("restart") : void run("restart"))} disabled={busy !== null || diskFull}>
            {busy === "restart" ? spinner : <RotateCcw />}
            {busy === "restart" ? t("restarting") : t("restart")}
          </Button>
        )}
        {stopButton("outline", () => (askFirst ? setConfirming("stop") : void run("stop")), "col-start-2")}
      </div>
    );
  }

  return (
    <div className={cn("flex flex-col items-end gap-1", className)}>
      {control}
      {diskFull && !effectiveStopOnly && !retiring && <p role="status" className="max-w-xs text-right text-xs text-destructive">{diskBlockedText(disk, t)}</p>}
      {error && (
        <p role="alert" className="max-w-xs animate-slide-down text-right text-xs text-destructive">
          {error}
        </p>
      )}
    </div>
  );
}
