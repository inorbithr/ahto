/** The one HTML escaper: text, double- or single-quoted attributes. Markdown, diagrams and the prerendered pages use it. */
export const esc = (s: string) => s.replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;").replace(/"/g, "&quot;").replace(/'/g, "&#39;");
