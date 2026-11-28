import { Route, Routes, useLocation } from "react-router-dom";
import { routes } from "./routes";
import { SideLegend } from "./components/SideLegend";

export function App() {
  // The customer page (/r/:token) is public and has its own header: no receptionist chrome.
  const customer = useLocation().pathname.startsWith("/r/");
  return (
    <div className={customer ? "app app-customer" : "app"}>
      {!customer && (
        <header className="topbar">
          <strong>Rodi Vision</strong>
          <SideLegend />
        </header>
      )}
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
