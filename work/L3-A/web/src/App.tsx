import { Route, Routes } from "react-router-dom";
import { routes } from "./routes";
import { SideLegend } from "./components/SideLegend";

export function App() {
  return (
    <div className="app">
      <header className="topbar">
        <strong>Rodi Vision</strong>
        <SideLegend />
      </header>
      <main>
        <Routes>
          {routes.map(({ path, component: C }) => (
            <Route key={path} path={path} element={<C />} />
          ))}
          <Route path="*" element={<p>Página no encontrada</p>} />
        </Routes>
      </main>
    </div>
  );
}
