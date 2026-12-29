let pending = '';

/** 返回上一页后需要显示一次的提示 */
export function setFlash(text: string): void {
  pending = text;
}

export function takeFlash(): string {
  const text = pending;
  pending = '';
  return text;
}
