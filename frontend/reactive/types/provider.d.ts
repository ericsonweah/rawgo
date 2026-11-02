import type { Router as MvcRouter } from './mvc.js';
export const router: MvcRouter & {resolve(options?: Record<string,unknown>): Promise<unknown>;close(reason?: unknown): Promise<void>;destroy(reason?: unknown): Promise<void>;reset(options?: Record<string,unknown>): Promise<unknown>;snapshot(): Record<string,unknown>;doctor(): Record<string,unknown>;readonly mode: string|null;readonly instance: unknown};
export {router as Router};
export default router;
