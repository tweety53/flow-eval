package com.gymie.workout.core.domain.cycle.cardio

/** What the member's race asks; [runs] is 4 a week and [longDay] is picked when they are null. */
data class MemberRace(
    val dist: Int,
    val weeks: Int,
    val km0: Double,
    val goal: RaceGoal,
    val runs: Int? = null,
    val longDay: Int? = null,
    val vdot: Double? = null,
)

/** Weekdays are 0 = Monday … 6 = Sunday; [runDays] are the days the member picked for runs. */
data class MemberInput(
    val race: MemberRace,
    val now: CardioNow = CardioNow.SOME,
    val runDays: List<Int>? = null,
)

/** The race plan and the weekdays its runs go on: every run day, the quality days [q] among them and the long run's day. */
data class MemberPlanResult(
    val race: RacePlanResult,
    val runDays: List<Int>,
    val q: List<Int>,
    val longDay: Int,
)

object RaceMemberPlan {
    fun plan(m: MemberInput): MemberPlanResult {
        val mr = m.race
        val rp =
            RacePlan.plan(
                RaceInput(
                    dist = mr.dist,
                    weeks = mr.weeks,
                    km0 = mr.km0,
                    runs = mr.runs ?: 4,
                    goal = mr.goal,
                    now = m.now,
                    vdot = mr.vdot,
                ),
            )
        val runsA = rp.weeks[0].runs
        val pick = m.runDays
        val qq =
            listOf(1, 3)
                .filter { pick == null || it in pick }
                .take(minOf(2, rp.strategy.quality))
        val ld = mr.longDay ?: pickedLongDay(pick)
        val rd = (listOf(ld) + qq).toMutableList()
        (pick ?: listOf(5, 0, 2, 4)).forEach { d -> if (rd.size < runsA && d !in rd) rd += d }
        return MemberPlanResult(rp, rd, qq, ld)
    }

    /** The long run's day: the member's picked days' first of Sunday, Saturday, Monday, Friday…, else Sunday. */
    private fun pickedLongDay(pick: List<Int>?): Int = pick?.let { p -> listOf(6, 5, 0, 4, 3, 2, 1).firstOrNull { it in p } } ?: 6
}
