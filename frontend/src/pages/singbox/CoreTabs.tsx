import type { ReactElement, ReactNode } from 'react';
import { Tabs } from 'antd';
import { useMediaQuery } from '@/hooks/useMediaQuery';
import { catTabLabel } from '@/pages/settings/catTabLabel';

type Category = { key: string; icon: ReactElement; label: string; children: ReactNode };

/** Same category strip as Xray. Main sections stay in the sidebar. */
export default function CoreTabs({
  items,
  activeKey,
  onChange,
}: {
  items: Category[];
  activeKey?: string;
  onChange?: (key: string) => void;
}) {
  const { isMobile } = useMediaQuery();
  return (
    <Tabs
      className={isMobile ? 'core-tabs icons-only' : 'core-tabs'}
      tabBarGutter={isMobile ? 0 : 10}
      activeKey={activeKey}
      onChange={onChange}
      items={items.map(({ key, icon, label, children }) => ({
        key,
        label: catTabLabel(icon, label, isMobile),
        children,
      }))}
    />
  );
}
