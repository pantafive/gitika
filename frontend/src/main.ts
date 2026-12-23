import { mount } from "svelte";
import "./app.css";
import App from "./App.svelte";
import { connect } from "./lib/api";
import { speak } from "./lib/i18n";
import { Store } from "./lib/store.svelte";

const target = document.getElementById("app");
if (target === null) {
  throw new Error("index.html has no #app element");
}

const backend = await connect();
// Words are picked as components render, so the language has to be known before anything mounts.
speak(
  await backend.state().then(
    (state) => state.language,
    () => "",
  ),
);
const store = new Store(backend);
mount(App, { target, props: { store } });
