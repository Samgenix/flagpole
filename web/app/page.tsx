import ExposuresTable from "./exposures-table";
import FlagsTable from "./flags-table";
import FleetTable from "./fleet-table";
import RolloutsTable from "./rollouts-table";

export default function Page() {
  return (
    <main>
      <h1>flagpole status</h1>
      <p>
        Every pod whose agent polls the flagpole server and the config version
        it holds, then every staged change and how far it has got, then every
        flag and experiment and its current state, then how many users have
        been shown each experiment variant. This page is read-only.
      </p>
      <FleetTable />
      <RolloutsTable />
      <FlagsTable />
      <ExposuresTable />
    </main>
  );
}
