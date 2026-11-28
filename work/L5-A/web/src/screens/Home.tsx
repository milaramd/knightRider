import { Link } from "react-router-dom";

export function Home() {
  return (
    <section>
      <h1>Recepción de vehículo</h1>
      <p>4 ruedas + vuelta de 360° en menos de 3 minutos.</p>
      <p><Link className="btn primary" to="/recepcion/nueva">Nueva recepción</Link></p>
      <p><Link to="/subir">Subir fotos o vídeo existentes</Link></p>
    </section>
  );
}
