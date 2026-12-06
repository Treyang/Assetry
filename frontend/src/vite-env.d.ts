/// <reference types="vite/client" />

export interface MygoBridge {
  call<T = unknown>(method: string, ...args: unknown[]): Promise<T>
  on?(event: string, listener: (payload: unknown) => void): (() => void) | void
  off?(event: string, listener: (payload: unknown) => void): void
}

declare global {
  interface Window {
    mygo?: MygoBridge
  }
}
