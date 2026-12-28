import SingBoxPage from './SingBoxPage';

// Gateway and AdBlock use the same editor navigation and theme as every other
// sing-box section. Deep links are handled directly inside SingBoxPage.
export default function SingBoxRoutePage({ upstream }: { upstream: boolean }) {
  return <SingBoxPage upstream={upstream} />;
}
