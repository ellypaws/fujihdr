import { render } from "preact";
import { App } from "./App.tsx";
import { connect, loadSnapshot } from "./state.ts";

render(<App />, document.getElementById("app")!);
void loadSnapshot();
connect();
