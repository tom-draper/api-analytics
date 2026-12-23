export function formatUserID(ipAddress: string | null, customUserID: string | null) {
	// Requests hold null for a missing value where the top users list holds ''
	return `${ipAddress ?? ''}||${customUserID ?? ''}`;
}

export function userTargeted(
	targetUser: { ipAddress: string; userID: string; composite: boolean },
	ipAddress: string,
	userID: string
) {
	if (!targetUser) {
		return false;
	}

	if (targetUser.composite) {
		return (
			formatUserID(ipAddress, userID) ===
			formatUserID(targetUser.ipAddress, targetUser.userID)
		);
	} else {
		return targetUser.userID === userID;
	}
}

export function formatDisplayUserID(
	targetUser: { ipAddress: string; userID: string; composite: boolean } | null
) {
	if (!targetUser) {
		return '';
	}

	if (targetUser.composite && targetUser.ipAddress && targetUser.userID) {
		return `${targetUser.ipAddress} + ${targetUser.userID}`;
	} else {
		return targetUser.userID || targetUser.ipAddress || '';
	}
}
