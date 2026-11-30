# Projects collection and detail pages

Open Projects using the project selector in the sidebar. The collection offers folder cards and a semantic table, search by name/description, and sorting by recently updated, creation date or name. The folder/table preference is remembered locally. Both views expose the same project actions through each project's menu.

**New project** opens a dialog. Name is required; description is optional. Errors preserve the entered values. Once creation returns a saved ID, a failed activation can be retried without creating that project again. Closing or navigating away from an unsaved creation/rename draft asks before discarding it. Successful creation activates the new workspace and opens its detail page.

Project cards display project metadata and counts and can be opened in Studio, exported, renamed, or deleted. Style editing is scoped to the active project via its project style controls.

Import, export, rename, inactive-project deletion and command-palette activation remain supported. The active project cannot be deleted from the collection. Exports remain JSON project data and media references, not a backup of files/native sessions.

## Verification

Automated Go and frontend checks (`npm run check`, `npm test`, `npm run build`) cover project metadata, style read/write guards, creation/activation safety, export/import, and deletion rules. No live project mutation or provider generation is used in these tests.
