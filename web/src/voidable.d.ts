import type { JSX } from '@solidjs/web';

// CSS-only patterns: @voidable/theme styles these tags and @voidable/ui does
// not type them. `voidable check` validates their attributes.
type Pattern<A = {}> = JSX.HTMLAttributes<HTMLElement> & A;

declare module '@solidjs/web' {
  namespace JSX {
    interface IntrinsicElements {
      'void-actions': Pattern<{ justify?: 'start' | 'end' | 'center' }>;
      'void-empty': Pattern<{ bordered?: boolean; size?: 'sm' | 'md' }>;
      'void-section': Pattern;
      'void-section-head': Pattern;
      'void-split': Pattern<{ ratio?: '1:1' | '2:1' | '1:2' | 'aside' }>;
      'void-stack': Pattern<{ gap?: 'tight' | 'inside' | 'stack' | 'group' | 'section' }>;
      'void-state': Pattern<{ color?: 'default' | 'success' | 'info' | 'warning' | 'caution' | 'error' | 'notice' | 'highlight' }>;
      'void-toolbar': Pattern;
    }
  }
}
