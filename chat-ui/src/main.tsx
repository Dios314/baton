import { createRoot } from 'react-dom/client'
import { App as AntApp, ConfigProvider } from 'antd'
import zhCN from 'antd/locale/zh_CN'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { Chat } from './Chat'
import './style.css'

const client = new QueryClient({
  defaultOptions: {
    queries: {
      staleTime: 3000,
      retry: 1,
      refetchOnWindowFocus: true,
    },
  },
})
createRoot(document.getElementById('root')!).render(
  <ConfigProvider
    locale={zhCN}
    theme={{
      token: {
        colorPrimary: '#077e6c',
        colorLink: '#087a6c',
        colorText: '#1c2b32',
        colorBorder: '#dfe5e8',
        colorTextSecondary: '#68787f',
        borderRadius: 9,
        controlHeight: 36,
        fontFamily:
          'Inter, -apple-system, BlinkMacSystemFont, "Segoe UI", "PingFang SC","Microsoft YaHei","Noto Sans SC", sans-serif',
      },
      components: { Button: { primaryShadow: 'none', defaultShadow: 'none' } },
    }}
  >
    <QueryClientProvider client={client}>
      <AntApp>
        <Chat />
      </AntApp>
    </QueryClientProvider>
  </ConfigProvider>,
)
