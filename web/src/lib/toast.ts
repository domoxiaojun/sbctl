import type { MessageInstance } from 'antd/es/message/interface'
import { getActiveLocale } from '@/lib/i18n'
import { translateRuntimeText } from '@/locales/runtime-i18n'

let messageApi: MessageInstance | null = null

export function bindAntdMessage(api: MessageInstance) {
  messageApi = api
}

function localize(content: string): string {
  return translateRuntimeText(content, getActiveLocale())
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
