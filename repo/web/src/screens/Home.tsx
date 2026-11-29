import { Link } from "react-router-dom";
import { Icon, useLens } from "../ui/glass";
import { UnfinishedInspections } from "./UnfinishedInspections";

const STEPS = [
  { icon: "car", title: "Matrícula", text: "10 s" },
  { icon: "tyre", title: "4 ruedas", text: "flanco + banda" },
  { icon: "video", title: "Vuelta 360°", text: "un vídeo" },
  { icon: "report", title: "Informe", text: "QR al cliente" },
];

export function Home() {
  const hero = useLens<HTMLElement>();
  return (
    <>
      <section ref={hero} className="glass glass--lens card hero">
        <span className="orb orb--accent" style={{ ["--size" as string]: "160px", top: "-50px", right: "-40px" }} aria-hidden="true" />
        <span className="eyebrow">Recepción de vehículo</span>
        <h1>Revisión de entrada<br />en menos de 3 min</h1>
        <p>Neumáticos medidos, datos del flanco leídos y daños localizados con la cámara del móvil.</p>
        <ul className="steps-preview">
          {STEPS.map((s) => (
            <li key={s.title} className="glass-inset">
              <Icon name={s.icon} />
              <b>{s.title}</b>
              {s.text}
            </li>
          ))}
        </ul>
        <Link className="btn btn--filled btn--xl btn--block" to="/recepcion/nueva">
          <Icon name="plus" /> Nueva recepción
        </Link>
      </section>

      <UnfinishedInspections />

      {/* Reports entry */}
      <section className="glass card">
        <ul className="list">
          <li>
            <Link className="list-item glass-inset" to="/informes">
              <span className="icon-tile"><Icon name="report" /></span>
              <span className="grow">
                <b>Informes</b>
                <span className="meta">Informes ya entregados a clientes</span>
              </span>
              <Icon name="chevron" />
            </Link>
          </li>
        </ul>
      </section>

      <section className="glass card">
        <ul className="list">
          <li>
            <Link className="list-item glass-inset" to="/subir">
              <span className="icon-tile"><Icon name="upload" /></span>
              <span className="grow">
                <b>Subir fotos o vídeo</b>
                <span className="meta">Archivos ya hechos con otro móvil o cámara</span>
              </span>
              <Icon name="chevron" />
            </Link>
          </li>
          <li>
            <Link className="list-item glass-inset" to="/l5">
              <span className="icon-tile"><Icon name="video" /></span>
              <span className="grow">
                <b>Vueltas 360° procesadas</b>
                <span className="meta">Revisar daños de vídeos ya analizados</span>
              </span>
              <Icon name="chevron" />
            </Link>
          </li>
        </ul>
      </section>
    </>
  );
}
