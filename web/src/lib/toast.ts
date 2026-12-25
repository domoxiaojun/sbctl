import type { MessageInstance } from 'antd/es/message/interface'

let messageApi: MessageInstance | null = null

export function bindAntdMessage(api: MessageInstance) {
  messageApi = api
}

export const toast = {
  success(content: string) {
    messageApi?.success(content)
  },
  error(content: string) {
    messageApi?.error(content)
  },
  info(content: string) {
    messageApi?.info(content)
  },
  warning(content: string) {
    messageApi?.warning(content)
  },
}
