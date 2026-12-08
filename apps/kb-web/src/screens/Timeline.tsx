// A timeline of what happened around a project or person: sessions, meetings, decisions and
// notes in date order, oldest first, so the next session is the last thing you read. The
// technical log of who-changed-what lives under Profile > Audit log, not here.
import { eventDate, isTentative, type TimelineEvent } from "../lib/schemas";
import { Chip, Empty, H3, Muted, Text, XStack, YStack, formatDay } from "../ui/kit";

/** Events oldest first; ties keep a stable order by id. */
export function chronological(events: readonly TimelineEvent[]): TimelineEvent[] {
  return events.toSorted((a, b) => {
    const d = eventDate(a).localeCompare(eventDate(b));
    return d !== 0 ? d : a.id.localeCompare(b.id);
  });
}

export function TimelineList({
  events,
  label,
  empty = "Nothing on the timeline yet.",
}: {
  events: readonly TimelineEvent[];
  label: string;
  empty?: string;
}): React.JSX.Element {
  if (events.length === 0) return <Empty>{empty}</Empty>;
  return (
    <ol className="kb-list" aria-label={label}>
      {chronological(events).map((e) => {
        const when = eventDate(e);
        return (
          <li key={e.id} className="kb-card">
            <YStack gap="2">
              <XStack gap="2" alignItems="center" flexWrap="wrap">
                <time dateTime={when} className="kb-num" style={{ fontSize: 13 }}>
                  {formatDay(when)}
                </time>
                <Chip tone="muted">{e.kind}</Chip>
                {isTentative(e) ? <Chip tone="warning">tentative</Chip> : null}
              </XStack>
              <H3>{e.title}</H3>
              {e.body ? (
                <Text color="text" style={{ whiteSpace: "pre-wrap" }}>
                  {e.body}
                </Text>
              ) : (
                <Muted>No notes.</Muted>
              )}
            </YStack>
          </li>
        );
      })}
    </ol>
  );
}
