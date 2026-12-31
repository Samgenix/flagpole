import FlagsTable from "./flags-table";
import FleetTable from "./fleet-table";

export default function Page() {
  return (
    <main>
      <h1>flagpole status</h1>
      <p>
        Every pod whose agent polls the flagpole server and the config version
        it holds, then every flag and experiment and its current state. This
        page is read-only.
      </p>
      <FleetTable />
      <FlagsTable />
    </main>
  );
}
