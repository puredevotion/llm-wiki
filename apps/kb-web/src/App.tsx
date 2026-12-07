// Routing and the auth gate: no token shows the token screen, no anonymous access.
import { useAuth, type AuthStore, authStore } from "./lib/auth";
import { useEffect } from "react";
import { hrefFor, useRoute } from "./lib/router";
import { CompaniesScreen, CompanyDetailScreen } from "./screens/Companies";
import { OverviewScreen } from "./screens/Overview";
import { PeopleScreen, PersonDetailScreen } from "./screens/People";
import { ProjectDetailScreen, ProjectsScreen } from "./screens/Projects";
import { ProfileScreen } from "./screens/Profile";
import { TasksScreen } from "./screens/Tasks";
import { TokenScreen } from "./screens/TokenScreen";
import { Page, Empty } from "./ui/kit";
import { Shell } from "./ui/Shell";

/** Old bookmarks: #/approvals and #/activity now live under the Profile tabs. */
function Redirect({ tab }: { tab: string }): React.JSX.Element {
  useEffect(() => {
    window.location.replace(hrefFor("/profile", { tab }));
  }, [tab]);
  return <ProfileScreen />;
}

function Screen(): React.JSX.Element {
  const { path } = useRoute();
  const [section, id] = path;
  switch (section) {
    case undefined:
    case "overview":
      return <OverviewScreen />;
    case "tasks":
      return <TasksScreen />;
    case "projects":
      return id ? <ProjectDetailScreen key={id} id={id} /> : <ProjectsScreen />;
    case "people":
      return id ? <PersonDetailScreen key={id} id={id} /> : <PeopleScreen />;
    case "companies":
      return id ? <CompanyDetailScreen key={id} id={id} /> : <CompaniesScreen />;
    case "profile":
      return <ProfileScreen />;
    case "approvals":
    case "activity":
      return <Redirect tab={section} />;
    default:
      return (
        <Page title="Not found">
          <Empty>There is nothing at this address.</Empty>
        </Page>
      );
  }
}

export function App({ store = authStore }: { store?: AuthStore }): React.JSX.Element {
  const { token } = useAuth(store);
  if (token === undefined) return <TokenScreen store={store} />;
  return (
    <Shell>
      <Screen />
    </Shell>
  );
}
