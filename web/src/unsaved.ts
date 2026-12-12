import { useEffect, useId } from 'react';

// Registry of forms that currently hold unsaved user input. The shell consults
// it before navigation and page unload so typed secrets are never lost silently.
const dirtyForms = new Set<string>();

export const hasUnsavedChanges = () => dirtyForms.size > 0;

export function useUnsavedChanges(dirty: boolean) {
  const id = useId();
  useEffect(() => {
    if (dirty) dirtyForms.add(id);
    else dirtyForms.delete(id);
    return () => {
      dirtyForms.delete(id);
    };
  }, [id, dirty]);
}
