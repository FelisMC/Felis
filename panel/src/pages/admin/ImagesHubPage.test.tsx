// @vitest-environment jsdom
import { useState } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router-dom";
import i18next from "i18next";
import { MainScrollContext } from "@/components/MainScroll";
import { PageHeaderHostContext } from "@/components/PageHeader";
import { ImagesHubPage } from "./ImagesHubPage";

const calls = vi.hoisted(() => ({
  listImages: vi.fn(),
  listBuilds: vi.fn(),
  listSubmissions: vi.fn(),
}));

vi.mock("@/lib/tier", () => ({
  useTier: () => ({
    loading: false,
    identity: { user_id: "owner-1", email: "owner@example.test", role: "owner" },
    isAdmin: true,
    isOwner: true,
  }),
}));
vi.mock("@/lib/config", () => ({ loadConfig: () => Promise.resolve({}) }));
vi.mock("@/lib/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/api")>();
  return { ...actual, api: { ...actual.api, ...calls } };
});

const t = (key: string) => i18next.t(key);

function ShellHarness({ initialEntry = "/admin/images" }: { initialEntry?: string }) {
  const [headerHost, setHeaderHost] = useState<HTMLDivElement | null>(null);
  const [main, setMain] = useState<HTMLElement | null>(null);

  return (
    <MemoryRouter initialEntries={[initialEntry]}>
      <MainScrollContext.Provider value={main}>
        <PageHeaderHostContext.Provider value={headerHost}>
          <div>
            <div ref={setHeaderHost} data-testid="header-host" />
            <main ref={setMain}>
              <ImagesHubPage />
            </main>
          </div>
        </PageHeaderHostContext.Provider>
      </MainScrollContext.Provider>
    </MemoryRouter>
  );
}

beforeEach(() => {
  for (const fn of Object.values(calls)) fn.mockReset();
  calls.listImages.mockResolvedValue([{ image_ref: "registry.felis.svc:5000/paper:1.21", source: "recommended", enabled: true }]);
  calls.listBuilds.mockResolvedValue({ builds: [], total: 0 });
  calls.listSubmissions.mockResolvedValue({ submissions: [], total: 0, counts: { pending_review: 0, approved: 0, rejected: 0 } });
});

afterEach(() => {
  vi.restoreAllMocks();
  return i18next.changeLanguage("en-US");
});

describe("ImagesHubPage header actions", () => {
  it("portals each tab primary action into the page header and clears it on tabs without actions", async () => {
    render(<ShellHarness />);

    const headerHost = screen.getByTestId("header-host");
    const main = screen.getByRole("main");

    const addBtn = await within(headerHost).findByRole("button", { name: t("admin:add_image_btn") });
    expect(within(main).queryByRole("button", { name: t("admin:add_image_btn") })).toBeNull();

    await userEvent.click(addBtn);
    expect(screen.getByRole("dialog", { name: t("admin:add_image_title") })).toBeTruthy();
    await userEvent.click(screen.getByRole("button", { name: t("common:cancel") }));

    await userEvent.click(screen.getByRole("tab", { name: t("admin:images_hub_tab_builds") }));
    expect(await within(headerHost).findByRole("button", { name: t("admin:trigger_build_title") })).toBeTruthy();
    expect(within(headerHost).queryByRole("button", { name: t("admin:add_image_btn") })).toBeNull();
    expect(within(main).queryByRole("button", { name: t("admin:trigger_build_title") })).toBeNull();

    await userEvent.click(screen.getByRole("tab", { name: t("admin:images_hub_tab_submissions") }));
    await screen.findByText(t("admin:no_submissions_title"));
    expect(within(headerHost).queryByRole("button", { name: t("admin:add_image_btn") })).toBeNull();
    expect(within(headerHost).queryByRole("button", { name: t("admin:trigger_build_title") })).toBeNull();
  });
});
