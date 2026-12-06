import { createContext, useContext } from 'react';
import type { FilesMode } from './FilesDialog';

// Cross-cutting UI actions (open dialogs) shared by the task table, sidebar and player.
export interface UiApi {
  openNewTask: () => void;
  openFiles: (taskId: string, mode: FilesMode) => void;
  openLimits: () => void;
}

export const UiContext = createContext<UiApi>({
  openNewTask: () => undefined,
  openFiles: () => undefined,
  openLimits: () => undefined,
});

export const useUi = () => useContext(UiContext);
