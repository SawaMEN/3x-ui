import { useCallback } from 'react';
import { useBeforeUnload, useBlocker } from 'react-router';

const editorPaths = new Set(['/singbox', '/outbound', '/routing', '/xray']);

export function useCoreNavigation(dirty: boolean, invalidJson: boolean) {
  useBeforeUnload(
    useCallback(
      (event) => {
        if (dirty) event.preventDefault();
      },
      [dirty],
    ),
  );
  return useBlocker(
    ({ currentLocation, nextLocation }) =>
      dirty &&
      (!editorPaths.has(nextLocation.pathname) ||
        (invalidJson &&
          (nextLocation.pathname !== currentLocation.pathname ||
            nextLocation.hash !== currentLocation.hash))),
  );
}
