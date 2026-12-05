// @vitest-environment jsdom
import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { act, fireEvent, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router-dom";
import i18next from "i18next";
import { SubmissionsPage } from "./SubmissionsPage";
import type { Submission, SubmissionPage } from "@/lib/types";

const calls = vi.hoisted(() => ({
  listSubmissions: vi.fn(),
  approveSubmission: vi.fn(),
  downloadSubmissionContext: vi.fn(),
}));
vi.mock("@/lib/config", () => ({ loadConfig: () => Promise.resolve({}) }));
vi.mock("@/lib/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/api")>();
  return { ...actual, api: { ...actual.api, ...calls } };
});

const SUB: Submission = {
  id: "sub-7",
  submitted_by: "player@example.test",
  display_name: "Sky Block Pack",
  context_ref: "submissions/sub-7.tar.gz",
  status: "pending_review",
  created_at: new Date().toISOString(),
  context_sha256: "c".repeat(64),
  context_uploaded_at: "2026-12-04T10:00:00.000Z",
};

// One row of a 23-row queue: the rest live on the server's other pages.
const PAGE: SubmissionPage = {
  submissions: [SUB],
  total: 23,
  counts: { pending_review: 5, approved: 17, rejected: 1 },
};

beforeEach(() => {
  calls.listSubmissions.mockReset();
  calls.listSubmissions.mockResolvedValue(PAGE);
  calls.approveSubmission.mockReset();
  calls.approveSubmission.mockResolvedValue({ ...SUB, status: "approved" });
  calls.downloadSubmissionContext.mockReset();
  calls.downloadSubmissionContext.mockResolvedValue(SUB.context_sha256);
});
afterEach(() => {
  vi.useRealTimers();
  vi.restoreAllMocks();
  return i18next.changeLanguage("en-US");
});

function renderPage() {
  return render(
    <MemoryRouter>
      <SubmissionsPage />
    </MemoryRouter>,
  );
}

describe("SubmissionsPage", () => {
  it("counts the whole queue from the server's counts, whatever one page holds", async () => {
    renderPage();
    await screen.findByText("Sky Block Pack");
    expect(screen.getByRole("radio", { name: "All (23)" }).getAttribute("aria-checked")).toBe("true");
    expect(screen.getByRole("radio", { name: "Pending Review (5)" })).toBeTruthy();
    expect(screen.getByRole("radio", { name: "Approved (17)" })).toBeTruthy();
    expect(screen.getByRole("radio", { name: "Rejected (1)" })).toBeTruthy();
    expect(screen.getByText("Page 1 of 3")).toBeTruthy();
  });

  it("asks the server for each page and filter, and a new filter or search starts at page one", async () => {
    renderPage();
    await screen.findByText("Sky Block Pack");
    expect(calls.listSubmissions).toHaveBeenLastCalledWith({ limit: 10, offset: 0 });

    await userEvent.click(screen.getByRole("button", { name: "Next" }));
    await vi.waitFor(() => expect(calls.listSubmissions).toHaveBeenLastCalledWith({ limit: 10, offset: 10 }));

    await userEvent.click(screen.getByRole("radio", { name: "Approved (17)" }));
    await vi.waitFor(() =>
      expect(calls.listSubmissions).toHaveBeenLastCalledWith({ status: "approved", limit: 10, offset: 0 }),
    );

    await userEvent.click(screen.getByRole("button", { name: "Next" }));
    await vi.waitFor(() =>
      expect(calls.listSubmissions).toHaveBeenLastCalledWith({ status: "approved", limit: 10, offset: 10 }),
    );
    await userEvent.type(screen.getByRole("textbox"), "  sky ");
    await vi.waitFor(() =>
      expect(calls.listSubmissions).toHaveBeenLastCalledWith({ status: "approved", query: "sky", limit: 10, offset: 0 }),
    );
  });

  // The clock moves only when the test moves it, so the page is turned before
  // the search box's pause has run out however fast the machine is.
  it("keeps a page turned to right after the queue loads", async () => {
    vi.useFakeTimers();
    renderPage();
    await act(() => vi.advanceTimersByTimeAsync(0));
    expect(screen.getByText("Page 1 of 3")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Next" }));
    await act(() => vi.advanceTimersByTimeAsync(0));
    expect(calls.listSubmissions).toHaveBeenLastCalledWith({ limit: 10, offset: 10 });
    await act(() => vi.advanceTimersByTimeAsync(1_000));
    expect(calls.listSubmissions).toHaveBeenLastCalledWith({ limit: 10, offset: 10 });
    expect(screen.getByText("Page 2 of 3")).toBeTruthy();
  });

  it("steps back to the last page that still has rows when its own page comes back empty", async () => {
    // Reviews elsewhere shrank the queue to 20 rows, so page 3 is gone.
    calls.listSubmissions.mockImplementation(async ({ offset }: { offset: number }) =>
      offset === 20 ? { ...PAGE, submissions: [], total: 20 } : PAGE,
    );
    renderPage();
    await screen.findByText("Sky Block Pack");
    await userEvent.click(screen.getByRole("button", { name: "Next" }));
    await screen.findByText("Page 2 of 3");
    await userEvent.click(screen.getByRole("button", { name: "Next" }));
    await vi.waitFor(() => expect(calls.listSubmissions.mock.calls.map(([o]) => o.offset)).toEqual([0, 10, 20, 10]));
    expect(await screen.findByText("Sky Block Pack")).toBeTruthy();
  });

  it("says nothing matched when a filter empties the page, and hides the pager for one page", async () => {
    renderPage();
    await screen.findByText("Sky Block Pack");
    calls.listSubmissions.mockResolvedValue({ ...PAGE, submissions: [], total: 0 });
    await userEvent.click(screen.getByRole("radio", { name: "Rejected (1)" }));
    expect(await screen.findByText("No matches")).toBeTruthy();
    expect(screen.queryByText(/^Page \d+ of/)).toBeNull();
  });

  it("opens confirmation without falling back to the listed digest and requires download or manual sha256", async () => {
    renderPage();
    await screen.findByText("Sky Block Pack");

    await userEvent.click(screen.getByRole("button", { name: "Approve" }));
    expect(calls.approveSubmission).not.toHaveBeenCalled();

    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByText("Approve Submission")).toBeTruthy();
    expect(within(dialog).getByText(SUB.context_sha256!)).toBeTruthy();
    expect(within(dialog).getByText(/Last upload:/)).toBeTruthy();

    const confirmBtn = within(dialog).getByRole("button", { name: "Confirm Approve" }) as HTMLButtonElement;
    expect(confirmBtn.disabled).toBe(true);

    // Downloading inside the dialog verifies the digest and unlocks confirmation.
    await userEvent.click(within(dialog).getByRole("button", { name: "Download context" }));
    expect(calls.downloadSubmissionContext).toHaveBeenCalledWith("sub-7");
    await vi.waitFor(() => expect(confirmBtn.disabled).toBe(false));
    expect(within(dialog).getByText(/Matches the archive downloaded/)).toBeTruthy();

    await userEvent.click(confirmBtn);
    await vi.waitFor(() => expect(calls.approveSubmission).toHaveBeenCalledWith("sub-7", "c".repeat(64)));
  });

  it("accepts manual sha256 when reviewed elsewhere, and blocks approval if a downloaded digest became stale", async () => {
    const manualDigest = "a".repeat(64);
    const replacementDigest = "d".repeat(64);
    calls.downloadSubmissionContext.mockResolvedValue("b".repeat(64));

    renderPage();
    await screen.findByText("Sky Block Pack");

    // Manual 64-hex digest entry unlocks confirmation without falling back to sub.context_sha256.
    await userEvent.click(screen.getByRole("button", { name: "Approve" }));
    const dialog = await screen.findByRole("dialog");
    const confirmBtn = within(dialog).getByRole("button", { name: "Confirm Approve" }) as HTMLButtonElement;
    const input = within(dialog).getByLabelText("Verified SHA-256 Digest");
    await userEvent.type(input, manualDigest);
    expect(confirmBtn.disabled).toBe(false);
    await userEvent.click(confirmBtn);
    await vi.waitFor(() => expect(calls.approveSubmission).toHaveBeenCalledWith("sub-7", manualDigest));

    // Downloading an older digest that no longer matches the listed context disables confirmation.
    calls.listSubmissions.mockResolvedValue({ ...PAGE, submissions: [{ ...SUB, context_sha256: replacementDigest }] });
    await userEvent.click(screen.getByRole("button", { name: "Approve" }));
    const staleDialog = await screen.findByRole("dialog");
    await userEvent.click(within(staleDialog).getByRole("button", { name: "Download context" }));
    await vi.waitFor(() => expect(within(staleDialog).getByText(/was replaced by a new upload/)).toBeTruthy());
    const staleConfirm = within(staleDialog).getByRole("button", { name: "Confirm Approve" }) as HTMLButtonElement;
    expect(staleConfirm.disabled).toBe(true);
  });

  it("restores this admin's last download from the server after a reload", async () => {
    const replaced = { ...SUB, id: "sub-8", display_name: "Replaced Pack", reviewed_sha256: "b".repeat(64) };
    const checked = { ...SUB, reviewed_sha256: SUB.context_sha256 };
    calls.listSubmissions.mockResolvedValue({ ...PAGE, submissions: [checked, replaced] });
    renderPage();

    await userEvent.click(await screen.findByText("Replaced Pack"));
    expect(screen.getByText(/was replaced by a new upload/)).toBeTruthy();
    const approveButtons = screen.getAllByRole("button", { name: "Approve" }) as HTMLButtonElement[];
    expect(approveButtons.map((b) => b.disabled)).toEqual([false, true]);

    await userEvent.click(approveButtons[0]);
    const dialog = await screen.findByRole("dialog");
    await userEvent.click(within(dialog).getByRole("button", { name: "Confirm Approve" }));
    await vi.waitFor(() => expect(calls.approveSubmission).toHaveBeenCalledWith("sub-7", SUB.context_sha256));
    expect(calls.downloadSubmissionContext).not.toHaveBeenCalled();
  });
});
