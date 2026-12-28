import { useEffect } from "react";
import { Image, Pressable, View } from "react-native";
import Animated, { cancelAnimation, Easing, useAnimatedStyle, useSharedValue, withRepeat, withSequence, withTiming } from "react-native-reanimated";

import { haptics } from "./haptics";
import { useReducedMotion } from "./useReducedMotion";

const MARK = require("../assets/mascot.png");
const ASPECT = 200 / 256;

export type UpdateMascotProps = {
	size?: number;
	shadowColor: string;
	finale: boolean;
};

export function UpdateMascot({ size = 260, shadowColor, finale }: UpdateMascotProps) {
	const reduceMotion = useReducedMotion();
	const breath = useSharedValue(1);
	const poke = useSharedValue(1);
	const height = size * ASPECT;

	useEffect(() => {
		if (reduceMotion) return;
		breath.value = withRepeat(withTiming(1.03, { duration: 1600, easing: Easing.inOut(Easing.quad) }), -1, true);
		return () => {
			cancelAnimation(breath);
			breath.value = 1;
		};
	}, [reduceMotion, breath]);

	useEffect(() => {
		if (!finale) return;
		haptics.success();
		if (!reduceMotion) poke.value = withTiming(0.9, { duration: 500 });
	}, [finale, reduceMotion, poke]);

	const markStyle = useAnimatedStyle(() => ({ transform: [{ scale: breath.value * poke.value }] }));

	return (
		<Pressable
			onPress={() => {
				if (finale) return;
				haptics.tap();
				if (!reduceMotion) poke.value = withSequence(withTiming(0.94, { duration: 90 }), withTiming(1, { duration: 220 }));
			}}
			accessibilityRole="image"
			accessibilityLabel="PullCrew logo"
		>
			<View style={{ width: size, height }}>
				<View style={{ position: "absolute", left: size * 0.25, bottom: -height * 0.06, width: size * 0.5, height: height * 0.05, borderRadius: height * 0.025, backgroundColor: shadowColor }} />
				<Animated.View style={markStyle}>
					<Image source={MARK} style={{ width: size, height }} resizeMode="contain" />
				</Animated.View>
			</View>
		</Pressable>
	);
}
