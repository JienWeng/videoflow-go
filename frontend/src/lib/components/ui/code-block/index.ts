import Content from "./code-block-content.svelte";
import Line, {
	codeBlockLineVariants,
	type CodeBlockLineToken,
	type CodeBlockLineVariant,
} from "./code-block-line.svelte";
import Root, {
	codeBlockVariants,
	type CodeBlockSize,
	type CodeBlockVariant,
} from "./code-block.svelte";

export {
	Root,
	Content,
	Line,
	codeBlockVariants,
	codeBlockLineVariants,
	type CodeBlockVariant,
	type CodeBlockSize,
	type CodeBlockLineVariant,
	type CodeBlockLineToken,
	//
	Root as CodeBlock,
	Content as CodeBlockContent,
	Line as CodeBlockLine,
};
