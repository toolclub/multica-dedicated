"use client";

// Member credential destinations (sub-requirement 10, spec CU-3/CU-4).
//
// Read-only audit of the calling workspace's outbound use of personal
// variables: who sent which variable NAMES to an agent owned by another
// workspace, and when. The server is the only permission point — an
// owner/admin receives every member's rows, a plain member receives only
// their own — so this component never filters client-side; it only explains
// which scope the rows represent. It renders names and timestamps, never a
// value, task content, issue/chat title or the publisher's task id (CU-3).
import { useQuery } from "@tanstack/react-query";
import {
  credentialUsageOptions,
  type CredentialUsageEntry,
} from "@multica/core/seeyon/sharing";
import { useCurrentMember } from "@multica/core/permissions";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@multica/ui/components/ui/table";
import { useLocale, useT, useTimeAgo } from "../../i18n";

/** Props of the governance block's credential-destination list. */
export interface CredentialUsageListProps {
  /** Calling workspace; the server scopes rows by the caller's role. */
  wsId: string;
}

const DASH = "—";

/**
 * Formats an audit timestamp in the UI language. A malformed value degrades to
 * a dash: the row still says who sent what even when its time cannot be read.
 */
function formatUsedAt(locale: string, iso: string): string {
  if (!iso) return DASH;
  const date = new Date(iso);
  if (Number.isNaN(date.getTime())) return DASH;
  return new Intl.DateTimeFormat(locale, {
    dateStyle: "medium",
    timeStyle: "short",
  }).format(date);
}

export function CredentialUsageList(props: CredentialUsageListProps) {
  const { t } = useT("agents");
  const locale = useLocale();
  const timeAgo = useTimeAgo();
  const { role } = useCurrentMember(props.wsId);
  const query = useQuery(credentialUsageOptions(props.wsId));

  const canGovern = role === "owner" || role === "admin";
  const summary = query.data?.summary;
  const rows = query.data?.entries ?? [];

  return (
    <section
      data-testid="credential-usage"
      aria-label={t(($) => $.sharing_governance.credential_usage.title)}
      className="space-y-2"
    >
      <div className="flex flex-wrap items-baseline justify-between gap-x-3 gap-y-1">
        <h3 className="text-body font-medium">
          {t(($) => $.sharing_governance.credential_usage.title)}
        </h3>
        {summary ? (
          <p className="text-caption text-muted-foreground">
            {[
              t(($) => $.sharing_governance.credential_usage.tasks, {
                count: summary.tasks,
              }),
              t(($) => $.sharing_governance.credential_usage.members, {
                count: summary.members,
              }),
              t(($) => $.sharing_governance.credential_usage.variables, {
                count: summary.variables,
              }),
            ].join(" · ")}
          </p>
        ) : null}
      </div>
      {/* Why the list length differs by role: the server scopes it, so a
          member must not read a short list as "nobody else sent anything". */}
      <p
        data-testid="credential-usage-scope"
        className="text-caption leading-relaxed text-muted-foreground"
      >
        {canGovern
          ? t(($) => $.sharing_governance.credential_usage.scope_admin)
          : t(($) => $.sharing_governance.credential_usage.scope_member)}
      </p>

      {query.isPending ? (
        <p className="text-caption text-muted-foreground" role="status">
          {t(($) => $.sharing_governance.credential_usage.loading)}
        </p>
      ) : query.isError ? (
        // Deliberately distinct from the empty state: a failed read must not
        // look like a clean audit (spec AC5).
        <p
          data-testid="credential-usage-error"
          className="text-caption text-destructive"
          role="alert"
        >
          {t(($) => $.sharing_governance.credential_usage.load_failed)}
        </p>
      ) : rows.length === 0 ? (
        <p
          data-testid="credential-usage-empty"
          className="text-caption text-muted-foreground"
        >
          {t(($) => $.sharing_governance.credential_usage.empty)}
        </p>
      ) : (
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead scope="col">
                {t(($) => $.sharing_governance.credential_usage.columns.time)}
              </TableHead>
              <TableHead scope="col">
                {t(($) => $.sharing_governance.credential_usage.columns.member)}
              </TableHead>
              <TableHead scope="col">
                {t(($) => $.sharing_governance.credential_usage.columns.agent)}
              </TableHead>
              <TableHead scope="col">
                {t(
                  ($) => $.sharing_governance.credential_usage.columns.workspace,
                )}
              </TableHead>
              <TableHead scope="col">
                {t(
                  ($) => $.sharing_governance.credential_usage.columns.variables,
                )}
              </TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {rows.map((entry, index) => (
              <CredentialUsageRow
                key={`${entry.agentId}:${entry.userId}:${entry.usedAt}:${index}`}
                entry={entry}
                locale={locale}
                timeAgo={timeAgo}
                unknownMember={t(
                  ($) => $.sharing_governance.unknown_member,
                )}
              />
            ))}
          </TableBody>
        </Table>
      )}
    </section>
  );
}

function CredentialUsageRow({
  entry,
  locale,
  timeAgo,
  unknownMember,
}: {
  entry: CredentialUsageEntry;
  locale: string;
  timeAgo: (iso: string) => string;
  unknownMember: string;
}) {
  return (
    <TableRow data-testid="credential-usage-row">
      <TableCell className="text-muted-foreground">
        {/* The raw ISO stays available on hover/copy; the visible text is the
            localized absolute time, and a relative hint keeps it scannable. */}
        <time dateTime={entry.usedAt} title={entry.usedAt}>
          {formatUsedAt(locale, entry.usedAt)}
        </time>
        <span className="ml-2 text-caption text-faint-foreground">
          {timeAgo(entry.usedAt)}
        </span>
      </TableCell>
      <TableCell>{entry.userName || unknownMember}</TableCell>
      <TableCell>{entry.agentName || DASH}</TableCell>
      <TableCell>
        {entry.publisherWorkspaceName || entry.publisherWorkspaceId || DASH}
      </TableCell>
      <TableCell className="font-mono text-caption">
        {entry.variables.length > 0 ? entry.variables.join(", ") : DASH}
      </TableCell>
    </TableRow>
  );
}
