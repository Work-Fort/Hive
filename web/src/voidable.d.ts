import '@voidable/ui/types/solid';
import type { JSX as SolidJSX } from 'solid-js';

// CSS-only patterns: @voidable/theme styles these tags and @voidable/ui does
// not type them. `voidable check` validates their attributes.
type Pattern<A = {}> = SolidJSX.HTMLAttributes<HTMLElement> & A;

declare module 'solid-js' {
  namespace JSX {
    interface IntrinsicElements {
      'void-actions': Pattern<{ justify?: 'start' | 'end' | 'center' }>;
      'void-empty': Pattern<{ bordered?: boolean; size?: 'sm' | 'md' }>;
      'void-section': Pattern;
      'void-section-head': Pattern;
      'void-split': Pattern<{ ratio?: '1:1' | '2:1' | '1:2' | 'aside' }>;
      'void-stack': Pattern<{ gap?: 'tight' | 'inside' | 'stack' | 'group' | 'section' }>;
      'void-state': Pattern<{ [K in 'color' | 'attr:color']?: 'default' | 'success' | 'info' | 'warning' | 'caution' | 'error' | 'notice' | 'highlight' }>;
      'void-toolbar': Pattern;
    }
  }
}
