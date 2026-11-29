import type { ReactNode } from "react";
import { Navigate, Outlet } from "react-router-dom";
import { Loading } from "@/components/States";
import { useCapabilities } from "@/lib/features";

/** FullFelisOnly holds the server pages; a Felis-nano panel has none and sends visitors to their account. */
export function FullFelisOnly() {
  const caps = useCapabilities();
  if (!caps.configLoaded) return <Loading />;
  return caps.nano ? <Navigate to="/account" replace /> : <Outlet />;
}

/** NanoSwitch renders the Felis-nano variant of a page on a nano install. */
export function NanoSwitch({ nano, full }: { nano: ReactNode; full: ReactNode }) {
  const caps = useCapabilities();
  if (!caps.configLoaded) return <Loading />;
  return <>{caps.nano ? nano : full}</>;
}
