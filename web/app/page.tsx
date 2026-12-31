import AuditTable from "./audit-table";
import ConfigsTable from "./configs-table";
import ExposuresTable from "./exposures-table";
import FlagsTable from "./flags-table";
import FleetTable from "./fleet-table";
import RolloutsTable from "./rollouts-table";
import SignIn from "./sign-in";

export default function Page() {
  return (
    <main>
      <h1>flagpole portal</h1>
      <p>
        Every pod whose agent polls the flagpole server and the config version
        it holds, then every staged change and how far it has got, then every
        flag and experiment and its current state, then how many users have
        been shown each experiment variant, then every config with its
        history, then the audit log. Signed in, an owner can move a rollout
        and override a config in an emergency; each change asks for
        confirmation first.
      </p>
      <SignIn />
      <FleetTable />
      <RolloutsTable />
      <FlagsTable />
      <ExposuresTable />
      <ConfigsTable />
      <AuditTable />
    </main>
  );
}
