import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useAuthStore } from "../auth";
import { setAdminUserSuperAdmin, updateAdminInstanceConfig } from "./api";
import { adminKeys } from "./queries";
import type { AdminInstanceConfigUpdate } from "./types";

/** Writes the instance-config override set and seeds the cache with the
 *  server's authoritative post-write view. */
export function useUpdateAdminInstanceConfig() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (update: AdminInstanceConfigUpdate) =>
      updateAdminInstanceConfig(update),
    onSuccess: (data) => {
      queryClient.setQueryData(adminKeys.config(), data);
    },
  });
}

/** Grants or revokes the instance super-admin flag for one user. */
export function useSetAdminUserSuperAdmin() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: ({
      userId,
      isSuperAdmin,
    }: {
      userId: string;
      isSuperAdmin: boolean;
    }) => setAdminUserSuperAdmin(userId, isSuperAdmin),
    onSuccess: async (result) => {
      queryClient.invalidateQueries({ queryKey: adminKeys.users() });
      // Revoking your own flag must drop the console on this client: the route
      // guard reads the refreshed user, so refresh the session before the
      // invalidated user list re-renders.
      const me = useAuthStore.getState().user;
      if (me?.id === result.id) {
        await useAuthStore.getState().refreshMe().catch(() => {});
      }
    },
  });
}
