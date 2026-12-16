import { useMutation, useQueryClient } from "@tanstack/react-query";
import { api } from "../../api";
import { projectKeys } from "../../projects/queries";
import { projectResourceKeys } from "../../projects/resource-queries";
import type { ListProjectResourcesResponse } from "../../types";

/** Remove the cached binding only after the server has acknowledged deletion. */
export function useRemoveDirectoryBinding(wsId: string, projectId: string) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (resourceId: string) => api.deleteProjectResource(projectId, resourceId),
    onSuccess: (_result, resourceId) => {
      client.setQueryData<ListProjectResourcesResponse>(projectResourceKeys.list(wsId, projectId), (old) => {
        if (!old) return old;
        const resources = old.resources.filter((r) => r.id !== resourceId);
        return { ...old, resources, total: resources.length };
      });
    },
    onSettled: () => client.invalidateQueries({ queryKey: projectKeys.all(wsId) }),
  });
}
