/** A heading's anchor: lower case, letters, digits and dashes. The one rule for the Markdown view and the docs. */
export const slugify = (text: string) =>
  text
    .toLowerCase()
    .replace(/[`[\]]/g, "")
    .replace(/[^a-z0-9\s-]/g, "")
    .trim()
    .replace(/\s+/g, "-");
