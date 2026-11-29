import { describe, expect, it } from "vitest";
import {
  isJobActive,
  isJobFailed,
  isJobSucceeded,
  isServerLive,
  isServerRunning,
  isServerStopped,
  isServerTransient,
  isStaffPlatformRole,
  JobStatus,
  PlatformRoles,
  ServerPhase,
} from "./domain";

describe("domain phase helpers", () => {
  it("classifies server phases consistently", () => {
    expect(isServerRunning(ServerPhase.Running)).toBe(true);
    expect(isServerRunning(ServerPhase.Starting)).toBe(false);

    expect(isServerLive(ServerPhase.Running)).toBe(true);
    expect(isServerLive(ServerPhase.Starting)).toBe(true);
    expect(isServerLive(ServerPhase.Stopped)).toBe(false);

    expect(isServerTransient(ServerPhase.Starting)).toBe(true);
    expect(isServerTransient(ServerPhase.Stopping)).toBe(true);
    expect(isServerTransient(ServerPhase.Hibernating)).toBe(true);
    expect(isServerTransient(ServerPhase.Running)).toBe(false);

    expect(isServerStopped(ServerPhase.Stopped)).toBe(true);
    expect(isServerStopped(ServerPhase.Hibernated)).toBe(false);
  });
});

describe("domain job and role helpers", () => {
  it("classifies job statuses and staff roles", () => {
    expect(isJobActive(JobStatus.Pending)).toBe(true);
    expect(isJobActive(JobStatus.Queued)).toBe(true);
    expect(isJobActive(JobStatus.Running)).toBe(true);
    expect(isJobActive(JobStatus.Succeeded)).toBe(false);
    expect(isJobActive(JobStatus.Failed)).toBe(false);

    expect(isJobSucceeded(JobStatus.Succeeded)).toBe(true);
    expect(isJobFailed(JobStatus.Failed)).toBe(true);

    expect(isStaffPlatformRole(PlatformRoles.Owner)).toBe(true);
    expect(isStaffPlatformRole(PlatformRoles.Admin)).toBe(true);
    expect(isStaffPlatformRole(PlatformRoles.User)).toBe(false);
    expect(isStaffPlatformRole(undefined)).toBe(false);
  });
});
