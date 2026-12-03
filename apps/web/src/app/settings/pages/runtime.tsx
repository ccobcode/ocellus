import { RuntimeSettings } from "../runtime-settings";

export default function RuntimeSettingsPage() {
    return <RuntimeSettings ids={["assistant", "model", "session", "tool", "shell"]} />;
}
