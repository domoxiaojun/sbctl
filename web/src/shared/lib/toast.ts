import type { MessageInstance } from 'antd/es/message/interface'
import { translateActiveText } from '@/shared/lib/i18n'

let messageApi: MessageInstance | null = null

export function bindAntdMessage(api: MessageInstance) {
  messageApi = api
}

function localize(content: string): string {
  return translateActiveText(content)
}

export const toast = {
  success(content: string) {
    messageApi?.success(localize(content))
  },
  error(content: string) {
    messageApi?.error(localize(content))
  },
  info(content: string) {
    messageApi?.info(localize(content))
  },
  warning(content: string) {
    messageApi?.warning(localize(content))
  },
}
