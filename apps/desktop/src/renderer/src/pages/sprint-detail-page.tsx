import { useParams } from "react-router-dom";
import { SprintDetailPage as SharedSprintDetailPage } from "@multica/views/pm-sync";

export function SprintDetailPage() {
  const { id } = useParams<{ id: string }>();
  if (!id) return null;
  return <SharedSprintDetailPage sprintId={id} />;
}
