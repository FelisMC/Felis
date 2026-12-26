import { useMemo, useState } from "react";
import { Link } from "react-router";
import { Boxes, CheckCircle2, CircleSlash, Wrench } from "lucide-react";
import { useTranslation } from "react-i18next";
import { ConfirmDialog } from "@/components/ConfirmDialog";
import { PageHeaderActionPortal } from "@/components/PageHeader";
import { Pagination } from "@/components/Pagination";
import { SearchInput } from "@/components/SearchInput";
import { SegmentedControl } from "@/components/SegmentedControl";
import { StatCard } from "@/components/StatCard";
import { EmptyState, ErrorState, Loading } from "@/components/States";
import { Card, CardContent } from "@/components/ui/card";
import { api } from "@/lib/api";
import { useAsync, useStepBackOnEmptyPage } from "@/lib/hooks";
import { AddImageDialog } from "./images/AddImageDialog";
import { ImageRow } from "./images/ImageRow";
import { filterImages, PAGE_SIZE, type ImageStatusFilter } from "./images/images.utils";

export function ImageAdmin({ actionsHost }: { actionsHost: HTMLElement | null }) {
  const { t } = useTranslation("admin");
  const { data, error, loading, reload } = useAsync(api.listImages, []);
  // One row is enough, because the answer carries the total.
  const builds = useAsync(() => api.listBuilds({ limit: 1 }), []);
  const images = useMemo(() => data ?? [], [data]);
  const [removeRef, setRemoveRef] = useState<string | null>(null);
  const [search, setSearch] = useState("");
  const [status, setStatus] = useState<ImageStatusFilter>("all");
  const [page, setPage] = useState(1);

  const enabled = images.filter((image) => image.enabled).length;
  const disabled = images.length - enabled;
  const matching = useMemo(() => filterImages(images, search, status, t), [images, search, status, t]);
  const start = (page - 1) * PAGE_SIZE;
  const shown = matching.slice(start, start + PAGE_SIZE);
  useStepBackOnEmptyPage(shown.length === 0 && page > 1, setPage);

  async function remove() {
    if (!removeRef) return;
    try {
      await api.removeImage(removeRef);
    } finally {
      reload();
    }
  }

  function renderList() {
    if (loading && !data) return <div className="py-12"><Loading /></div>;
    if (error) return <div className="py-12"><ErrorState error={error} onRetry={reload} /></div>;
    if (matching.length === 0) {
      const filtered = search.trim() !== "" || status !== "all";
      return (
        <div className="p-4">
          <EmptyState
            title={t(filtered ? "search_no_results" : "no_images_title")}
            hint={t(filtered ? "search_no_results_hint" : "no_images_hint")}
          />
        </div>
      );
    }
    return (
      <>
        <div className="hidden select-none grid-cols-12 gap-3 border-b border-border/60 bg-muted px-3.5 py-2 text-[11px] text-muted-foreground md:grid">
          <div className="col-span-7">{t("table_ref")}</div>
          <div className="col-span-2">{t("table_source")}</div>
          <div className="col-span-2 text-center">{t("table_status")}</div>
          <div className="col-span-1 text-right">{t("table_action")}</div>
        </div>
        <div className="divide-y divide-border/50 select-text">
          {shown.map((image) => (
            <ImageRow key={image.image_ref} image={image} onRemove={() => setRemoveRef(image.image_ref)} />
          ))}
        </div>
        {matching.length > PAGE_SIZE && (
          <div className="p-4 border-t">
            <Pagination page={page} pageSize={PAGE_SIZE} total={matching.length} onChange={setPage} />
          </div>
        )}
      </>
    );
  }

  return (
    <div className="space-y-4">
      <PageHeaderActionPortal host={actionsHost}>
        <AddImageDialog onAdded={reload} />
      </PageHeaderActionPortal>

      <div className="grid grid-cols-1 gap-4 sm:grid-cols-4">
        <StatCard icon={Boxes} label={t("filter_all")} value={images.length} />
        <StatCard icon={CheckCircle2} label={t("enabled")} value={enabled} />
        <StatCard icon={CircleSlash} label={t("disabled")} value={disabled} />
        <Link
          to="/admin/images?tab=builds"
          className="block rounded-lg transition-shadow hover:shadow-md focus-visible:outline-hidden focus-visible:ring-2 focus-visible:ring-ring"
        >
          <StatCard icon={Wrench} label={t("builds_title")} value={builds.data?.total ?? "—"} />
        </Link>
      </div>

      <Card className="w-full overflow-hidden">
        <CardContent className="p-0">
          <div className="flex flex-col gap-2.5 border-b border-border/60 px-3.5 py-2.5 sm:flex-row">
            <SearchInput
              value={search}
              onChange={(next) => {
                setSearch(next);
                setPage(1);
              }}
              placeholder={t("images_search_placeholder")}
            />
            <SegmentedControl
              label={t("table_status")}
              value={status}
              onChange={(next) => {
                setStatus(next);
                setPage(1);
              }}
              segments={[
                { key: "all", label: t("filter_all"), count: images.length },
                { key: "enabled", label: t("filter_enabled"), count: enabled },
                { key: "disabled", label: t("filter_disabled"), count: disabled },
              ]}
            />
          </div>
          {renderList()}
        </CardContent>
      </Card>

      <ConfirmDialog
        open={removeRef !== null}
        onOpenChange={(open) => !open && setRemoveRef(null)}
        title={t("delete_image_title")}
        description={
          <>
            {t("delete_image_desc")}{" "}
            <code className="break-all font-mono text-foreground">{removeRef}</code>
          </>
        }
        confirmLabel={t("delete_image_confirm")}
        onConfirm={remove}
      />
    </div>
  );
}
