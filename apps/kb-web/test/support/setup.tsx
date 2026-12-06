import "@testing-library/jest-dom/vitest";
import * as React from "react";
import { afterEach, vi } from "vitest";
import { cleanup } from "@testing-library/react";

afterEach(() => {
  cleanup();
});

if (typeof window.matchMedia !== "function") {
  window.matchMedia = (query: string) => ({
    matches: false,
    media: query,
    onchange: null,
    addListener: () => undefined,
    removeListener: () => undefined,
    addEventListener: () => undefined,
    removeEventListener: () => undefined,
    dispatchEvent: () => false,
  });
}

// jsdom has no pointer capture; @use-gesture takes it on pointerdown.
if (typeof Element.prototype.setPointerCapture !== "function") {
  Element.prototype.setPointerCapture = () => undefined;
  Element.prototype.releasePointerCapture = () => undefined;
  Element.prototype.hasPointerCapture = () => false;
}

type Wrapper = React.JSXElementConstructor<{ children: React.ReactNode }>;

// Every component reads Tamagui's theme, so every render sits under the provider main.tsx mounts.
// Tamagui is loaded on the first import of @testing-library/react, not for specs that never render.
/* oxlint-disable typescript/no-unsafe-type-assertion -- the wrappers only add a provider. */
vi.mock("@testing-library/react", async (importOriginal) => {
  const [actual, { UIProvider }] = await Promise.all([
    importOriginal<typeof import("@testing-library/react")>(),
    import("../../src/ui/Provider"),
  ]);
  actual.configure({ asyncUtilTimeout: 5_000 });
  return {
    ...actual,
    render: ((ui: React.ReactElement, options?: { wrapper?: Wrapper }) => {
      const Inner = options?.wrapper;
      return actual.render(ui, {
        ...options,
        wrapper: function WithProvider({ children }: { children: React.ReactNode }) {
          return (
            <UIProvider>
              {Inner === undefined ? children : React.createElement(Inner, null, children)}
            </UIProvider>
          );
        },
      });
    }) as typeof actual.render,
  };
});
/* oxlint-enable typescript/no-unsafe-type-assertion */
