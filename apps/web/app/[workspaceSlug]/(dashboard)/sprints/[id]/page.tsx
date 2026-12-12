"use client";

import { use } from "react";
import { SprintDetailPage } from "@multica/views/pm-sync";

export default function Page({ params }: { params: Promise<{ id: string }> }) {
  const { id } = use(params);
  return <SprintDetailPage sprintId={id} />;
}
