import Action from "./attachment-action.svelte";
import Actions from "./attachment-actions.svelte";
import Content from "./attachment-content.svelte";
import Title from "./attachment-title.svelte";
import Root, {
	attachmentVariants,
	type AttachmentOrientation,
	type AttachmentSize,
	type AttachmentState,
} from "./attachment.svelte";

export {
	Root,
	Content,
	Title,
	Actions,
	Action,
	attachmentVariants,
	type AttachmentSize,
	type AttachmentOrientation,
	type AttachmentState,
	//
	Root as Attachment,
	Content as AttachmentContent,
	Title as AttachmentTitle,
	Actions as AttachmentActions,
	Action as AttachmentAction,
};
